package core

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/masterzen/winrm"
)

const winrmPort = 5985

// checkWinRM queries the service without signing in. WinRM then asks for
// authentication (401), which identifies it.
func checkWinRM(ctx context.Context, addr string) error {
	req, err := http.NewRequestWithContext(ctx, "POST", "http://"+addr+"/wsman", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/soap+xml;charset=UTF-8")
	c := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	resp, err := c.Do(req)
	if err != nil {
		var de *net.DNSError
		if errors.As(err, &de) {
			return fmt.Errorf("DNS: %s not found", de.Name)
		}
		return fmt.Errorf("WinRM is not reachable (%s)", addr)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		return fmt.Errorf("No WinRM service answers on %s", addr)
	}
	if !strings.Contains(strings.Join(resp.Header.Values("WWW-Authenticate"), ","), "Negotiate") {
		return errors.New("WinRM does not offer NTLM sign-in")
	}
	return nil
}

// runWinRM signs in with NTLM; the password itself is not sent
// and all commands are encrypted.
func runWinRM(ctx context.Context, host string, port int, user, pass, cmd string) error {
	p := winrm.NewParameters("PT30S", "en-US", 153600)
	enc, err := winrm.NewEncryption("ntlm")
	if err != nil {
		return err
	}
	p.TransportDecorator = func() winrm.Transporter { return enc }
	cl, err := winrm.NewClientWithParameters(winrm.NewEndpoint(host, port, false, false, nil, nil, nil, 30*time.Second), user, pass, p)
	if err != nil {
		return err
	}
	sh, err := cl.CreateShell()
	if err != nil {
		return explainWinRM(err, net.JoinHostPort(host, strconv.Itoa(port)))
	}
	defer sh.Close()
	c, err := sh.ExecuteWithContext(ctx, cmd)
	if err != nil {
		return explainWinRM(err, host)
	}
	defer c.Close()
	var out limited
	done := make(chan struct{}, 2)
	for _, r := range []interface{ Read([]byte) (int, error) }{c.Stdout, c.Stderr} {
		go func() {
			b := make([]byte, 1024)
			for {
				n, err := r.Read(b)
				out.Write(b[:n])
				if err != nil {
					done <- struct{}{}
					return
				}
			}
		}()
	}
	c.Wait()
	<-done
	<-done
	// If the connection breaks after the start, the PC is probably already
	// shutting down; waitOffline shows whether that is true.
	if c.Error() == nil && c.ExitCode() != 0 {
		return exitText(out.String(), c.ExitCode())
	}
	return nil
}

func exitText(out string, code int) error {
	if out = strings.TrimSpace(out); out != "" {
		return errors.New(out)
	}
	return fmt.Errorf("Exit code %d", code)
}

func explainWinRM(err error, addr string) error {
	t := err.Error()
	var ne net.Error
	switch {
	case strings.Contains(t, "returned HTTP 401"), strings.Contains(t, "re-authentication required"):
		return errors.New("Sign-in refused (wrong user or password, or not an administrator)")
	case strings.Contains(strings.ToLower(t), "access is denied"), strings.Contains(t, "Zugriff verweigert"):
		return errors.New("Access denied: the user needs administrator rights")
	case errors.As(err, &ne):
		return fmt.Errorf("WinRM is not reachable (%s)", addr)
	}
	if r := []rune(t); len(r) > 300 {
		t = string(r[:300]) + " …"
	}
	return errors.New("WinRM: " + t)
}
