// ewake-server runs ewake as a service with a web UI (HTTPS only).
package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/ewaldj/ewake/frontend"
	"golang.org/x/term"
)

const usage = `ewake-server %s – Wake on LAN with a web UI (HTTPS)

  ewake-server install [-listen :8443] [-cert file -key file]
                             set up or update the service and start it
  ewake-server uninstall     remove the service, keep the data
  ewake-server passwd        set a new password for the web UI
  ewake-server run           run in this window
  ewake-server version

Options for passwd and run:
  -data folder               default: %s
`

// version is the one of the app, from the About dialog.
func version() string {
	b, _ := frontend.Files.ReadFile("index.html")
	if m := regexp.MustCompile(`id="version">([0-9.]+)<`).FindSubmatch(b); m != nil {
		return string(m[1])
	}
	return "?"
}

func main() {
	if err := command(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func command(args []string) error {
	name := ""
	if len(args) > 0 {
		name, args = args[0], args[1:]
	}
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	switch name {
	case "install":
		listen := f.String("listen", "", "address and port, e.g. :8443 or 192.168.1.5:8443")
		cert, key := f.String("cert", "", "certificate (PEM)"), f.String("key", "", "private key (PEM)")
		if err := f.Parse(args); err != nil {
			return quiet(err)
		}
		if f.NArg() > 0 {
			return fmt.Errorf("unknown argument %q", f.Arg(0))
		}
		return install(*listen, *cert, *key)
	case "uninstall":
		if !isAdmin() {
			return errors.New(needAdmin)
		}
		if err := removeService(); err != nil {
			return err
		}
		fmt.Println("Service removed. Hosts and passwords are still in", dataDir)
		return nil
	case "passwd", "run":
		dir := f.String("data", dataDir, "data folder")
		logFile := f.String("log", "", "log file (default: this window)")
		if err := f.Parse(args); err != nil {
			return quiet(err)
		}
		d, err := filepath.Abs(*dir)
		if err != nil {
			return err
		}
		if name == "passwd" {
			return passwd(d)
		}
		if *logFile != "" {
			l, err := openLog(*logFile)
			if err != nil {
				return err
			}
			defer l.Close()
			log.SetOutput(l)
		}
		err = runService(func(ctx context.Context) error { return serve(ctx, d) })
		if err != nil {
			log.Print("Error: ", err)
		}
		return err
	case "version", "-version", "--version":
		fmt.Println(version())
		return nil
	case "", "help", "-h", "-help", "--help":
		fmt.Printf(usage, version(), dataDir)
		return nil
	}
	return fmt.Errorf("unknown command %q, see: ewake-server help", name)
}

func quiet(err error) error {
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	return err
}

// openLog starts a new file above 5 MB and keeps the previous one.
func openLog(p string) (*os.File, error) {
	if fi, err := os.Stat(p); err == nil && fi.Size() > 5<<20 {
		os.Remove(p + ".old")
		os.Rename(p, p+".old")
	}
	return os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
}

func runForeground(run func(context.Context) error) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return run(ctx)
}

func passwd(dir string) error {
	cfg := newConfigFile(dir)
	if _, err := cfg.get(); errors.Is(err, os.ErrNotExist) {
		if dir == dataDir { // the folder needs the right permissions first
			return errors.New("not installed yet, run: ewake-server install")
		}
	} else if err != nil {
		return err
	}
	pw, err := readPassword()
	if err != nil {
		return err
	}
	if err := checkNewPassword(pw); err != nil {
		return err
	}
	if err := cfg.set(func(c *config) { c.Hash = hashPassword(pw) }); err != nil {
		return err
	}
	if err := sameOwner(dir, cfg.path); err != nil {
		return err
	}
	c, _ := cfg.get()
	fmt.Printf("New password saved for user %q. All browsers are signed out.\n", c.User)
	return nil
}

func readPassword() (string, error) {
	in := int(os.Stdin.Fd())
	if !term.IsTerminal(in) { // for scripts: one line
		s, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && err != io.EOF {
			return "", err
		}
		return strings.TrimRight(s, "\r\n"), nil
	}
	ask := func(t string) (string, error) {
		fmt.Print(t)
		b, err := term.ReadPassword(in)
		fmt.Println()
		return string(b), err
	}
	a, err := ask("New password: ")
	if err != nil {
		return "", err
	}
	b, err := ask("Repeat: ")
	if err == nil && a != b {
		err = errors.New("the passwords are different")
	}
	return a, err
}

func install(listen, cert, key string) error {
	if !isAdmin() {
		return errors.New(needAdmin)
	}
	if (cert == "") != (key == "") {
		return errors.New("-cert and -key belong together")
	}
	for _, p := range []*string{&cert, &key} {
		if *p == "" {
			continue
		}
		var err error
		if *p, err = filepath.Abs(*p); err != nil {
			return err
		}
	}
	if cert != "" {
		if _, err := tls.LoadX509KeyPair(cert, key); err != nil {
			return fmt.Errorf("certificate: %w", err)
		}
	}
	if listen != "" {
		if _, port, err := net.SplitHostPort(listen); err != nil || port == "" {
			return fmt.Errorf("-listen %q: expected :port or address:port", listen)
		}
	}
	if err := stopService(); err != nil {
		return fmt.Errorf("stopping the service: %w", err)
	}
	if err := copyProgram(); err != nil {
		return err
	}
	if err := prepareData(); err != nil {
		return fmt.Errorf("%s: %w", dataDir, err)
	}
	cfg, pw := newConfigFile(dataDir), ""
	err := cfg.set(func(c *config) {
		if listen != "" {
			c.Listen = listen
		}
		if cert != "" {
			c.Cert, c.Key = cert, key
		}
		if c.Hash == "" {
			pw = newPassword()
			c.Hash = hashPassword(pw)
		}
	})
	if err != nil {
		return err
	}
	c, err := cfg.get()
	if err != nil {
		return err
	}
	ce, err := newCerts(dataDir, cfg)
	if err != nil {
		return err
	}
	if err := prepareData(); err != nil { // again for the new files
		return err
	}
	_, port, err := net.SplitHostPort(c.Listen)
	if err != nil {
		return fmt.Errorf("server.json: listen: %w", err)
	}
	if err := startService(port); err != nil {
		return err
	}
	fmt.Println("ewake-server", version(), "is installed.")
	if err := answers(c.Listen); err != nil {
		fmt.Printf("\nBut it does not answer yet: %v\nLook for the reason in: %s\n", err, logHint)
	}
	fmt.Println()
	host, _ := os.Hostname()
	fmt.Printf("  https://%s\n", net.JoinHostPort(host, port))
	for _, ip := range localIPs() {
		if ip.To4() != nil {
			fmt.Printf("  https://%s\n", net.JoinHostPort(ip.String(), port))
		}
	}
	fmt.Printf("\n  User:     %s\n", c.User)
	if pw != "" {
		fmt.Printf("  Password: %s   (shown only once, change it in the settings)\n", pw)
	} else {
		fmt.Println("  Password: unchanged")
	}
	if ce.self {
		fmt.Printf("\nThe certificate is self-signed, so the browser warns at the first visit.\nCompare its SHA-256 fingerprint:\n  %s\n", ce.fingerprint())
	}
	return nil
}

func copyProgram() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if a, err := os.Stat(self); err == nil {
		if b, err := os.Stat(program); err == nil && os.SameFile(a, b) {
			return nil
		}
	}
	b, err := os.ReadFile(self)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(program), 0o755); err != nil {
		return err
	}
	tmp := program + ".new" // renamed, so that a running program is never overwritten
	os.Remove(tmp)
	if err := os.WriteFile(tmp, b, 0o755); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return err
	}
	return os.Rename(tmp, program)
}

// answers waits until the service accepts connections.
func answers(listen string) error {
	host, port, _ := net.SplitHostPort(listen)
	if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
		host = "localhost"
	}
	var err error
	for range 20 {
		var c net.Conn
		if c, err = net.DialTimeout("tcp", net.JoinHostPort(host, port), time.Second); err == nil {
			return c.Close()
		}
		time.Sleep(500 * time.Millisecond)
	}
	return err
}
