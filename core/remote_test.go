package core

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// fakeHost is an SSH server that "powers off" after the command.
type fakeHost struct {
	port       int
	up         atomic.Bool
	cmd, stdin atomic.Value
	exit       byte
	logins     atomic.Int32
}

func newFakeHost(t *testing.T, user, pass string, exit byte) *fakeHost {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(priv)
	f := &fakeHost{exit: exit}
	f.up.Store(true)
	cfg := &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
		f.logins.Add(1)
		if c.User() == user && string(p) == pass {
			return nil, nil
		}
		return nil, errors.New("no")
	}}
	cfg.AddHostKey(signer)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	f.port = l.Addr().(*net.TCPAddr).Port
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				for nc := range chans {
					ch, rq, _ := nc.Accept()
					for r := range rq {
						if r.Type != "exec" {
							r.Reply(false, nil)
							continue
						}
						r.Reply(true, nil)
						f.cmd.Store(string(r.Payload[4:]))
						if strings.Contains(string(r.Payload), "-S") {
							b, _ := io.ReadAll(ch)
							f.stdin.Store(string(b))
						}
						if f.exit != 0 {
							io.WriteString(ch.Stderr(), "not allowed")
						} else {
							f.up.Store(false)
							l.Close()
						}
						ch.SendRequest("exit-status", false, []byte{0, 0, 0, f.exit})
						ch.Close()
					}
				}
			}()
		}
	}()
	return f
}

func (f *fakeHost) ping(context.Context, netip.Addr, time.Duration) (time.Duration, error) {
	if f.up.Load() {
		return time.Millisecond, nil
	}
	return 0, errors.New("aus")
}

func TestShutdown(t *testing.T) {
	for _, c := range []struct {
		os, user, wantCmd string
		force             bool
	}{
		{"linux", "admin", "LC_ALL=C sudo -k -S -p '' /sbin/shutdown -h now", false},
		{"linux", "root", "/sbin/shutdown -h now", false},
		{"windows", `COMPANY\admin`, "shutdown /s /t 0", false},
		{"windows", "admin", "shutdown /s /f /t 0", true},
	} {
		f := newFakeHost(t, c.user, "secret", 0)
		s := svc(t)
		s.ping = f.ping
		cr, err := s.SaveCredential(Credential{Username: c.user}, "secret", true, "", false)
		if err != nil {
			t.Fatal(err)
		}
		h, err := s.SaveHost(Host{Name: "x", MAC: "001122334455", Address: "127.0.0.1", Ports: []int{}, OS: c.os, Method: "ssh", CredentialID: cr.ID, SSHPort: f.port})
		if err != nil {
			t.Fatal(err)
		}
		p := s.PrepareShutdown([]string{h.ID})
		if p[0].State != "new" || p[0].Fingerprint == "" || f.logins.Load() != 0 {
			t.Fatalf("precheck: %+v", p)
		}
		s.ShutdownHosts(map[string]string{h.ID: p[0].Fingerprint}, c.force)
		if st := waitState(t, s, h.ID, "offline"); st.Text != "Shut down" {
			t.Fatal(st)
		}
		if f.cmd.Load() != c.wantCmd {
			t.Fatalf("command %q", f.cmd.Load())
		}
		if strings.Contains(c.wantCmd, "-S") && f.stdin.Load() != "secret\n" {
			t.Fatal("sudo password is missing")
		}
		if b, _ := os.ReadFile(s.path); strings.Contains(string(b), "secret") {
			t.Fatal("password is in hosts.json")
		}
		if err := s.DeleteCredential(cr.ID); err == nil {
			t.Fatal("credentials in use were deleted")
		}
	}
}

func TestShutdownRefused(t *testing.T) {
	f := newFakeHost(t, "admin", "secret", 1)
	s := svc(t)
	s.ping = f.ping
	cr, _ := s.SaveCredential(Credential{Username: "admin"}, "secret", true, "", false)
	h, _ := s.SaveHost(Host{Name: "x", MAC: "001122334455", Address: "127.0.0.1", OS: "linux", CredentialID: cr.ID, SSHPort: f.port})

	// Wrong key: the password must not be sent.
	s.ShutdownHosts(map[string]string{h.ID: "SHA256:wrong"}, false)
	if st := waitState(t, s, h.ID, "error"); !strings.Contains(st.Text, "has changed") || f.logins.Load() != 0 {
		t.Fatal(st, f.logins.Load())
	}
	p := s.PrepareShutdown([]string{h.ID})[0]
	if p.State != "changed" {
		t.Fatal(p)
	}
	job := func() remoteJob { return s.remoteJobs([]string{h.ID})[0] }
	s.change(func(d *data) error { d.Hosts[0].HostKey = p.Fingerprint; return nil })
	if err := s.shutdown(context.Background(), job(), false); err == nil || err.Error() != "not allowed" {
		t.Fatal(err)
	}
	s.secrets.Set(cr.ID, "wrong")
	if err := s.shutdown(context.Background(), job(), false); err == nil || err.Error() != "Sign-in refused" {
		t.Fatal(err)
	}
	// A new address drops the confirmed key, a new description does not.
	h.Description = "neu"
	if h, _ = s.SaveHost(h); h.HostKey == "" {
		t.Fatal("key lost")
	}
	h.Address = "127.0.0.2"
	if h, _ = s.SaveHost(h); h.HostKey != "" {
		t.Fatal("key kept")
	}
}

func TestWakeSkipsRunning(t *testing.T) {
	l, _ := net.ListenPacket("udp4", "127.0.0.1:0")
	defer l.Close()
	s := svc(t)
	s.SaveSettings(Settings{Broadcasts: []string{l.LocalAddr().String()}, WakeTimeout: 10})
	var up atomic.Bool
	up.Store(true)
	s.ping = func(context.Context, netip.Addr, time.Duration) (time.Duration, error) {
		if up.Load() {
			return time.Millisecond, nil
		}
		return 0, errors.New("aus")
	}
	h, _ := s.SaveHost(Host{Name: "x", MAC: "001122334455", Address: "127.0.0.1", Ports: []int{}})
	buf := make([]byte, 200)
	s.WakeHosts([]string{h.ID})
	if st := waitState(t, s, h.ID, "online"); !strings.HasPrefix(st.Text, "Was already running") {
		t.Fatal(st)
	}
	l.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	if _, _, err := l.ReadFrom(buf); err == nil {
		t.Fatal("running host was woken")
	}
	up.Store(false)
	s.WakeHosts([]string{h.ID})
	l.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, _, err := l.ReadFrom(buf); err != nil {
		t.Fatal("no packet", err)
	}
	up.Store(true)
	if st := waitState(t, s, h.ID, "online"); !strings.HasPrefix(st.Text, "Online") {
		t.Fatal(st)
	}
}

func TestTCPCheckAndPorts(t *testing.T) {
	l, _ := net.Listen("tcp4", "127.0.0.1:0")
	defer l.Close()
	p := l.Addr().(*net.TCPAddr).Port
	s := svc(t)
	s.ping = (&fakeHost{}).ping
	if st := s.probe(context.Background(), "k", "127.0.0.1", []int{1, p}); st.State != "online" || strings.Contains(st.Text, "Ping") {
		t.Fatal(st)
	}
	if st := s.probe(context.Background(), "k", "127.0.0.1", []int{1}); st.State != "offline" {
		t.Fatal(st)
	}
	if got, err := cleanPorts(nil); err != nil || !slices.Equal(got, []int{3389}) {
		t.Fatal(got, err)
	}
	if _, err := cleanPorts([]int{1, 2, 3, 4}); err == nil {
		t.Fatal("four ports allowed")
	}
}

func TestMigrate(t *testing.T) {
	p := filepath.Join(t.TempDir(), "hosts.json")
	os.WriteFile(p, []byte(`{"groups":[],"hosts":[{"id":"a","name":"n","mac":"00:11:22:33:44:55"}],"settings":{"broadcasts":["10.0.0.255"],"wakeTimeout":180,"checkInterval":60}}`), 0o600)
	d, _, err := load(p)
	if err != nil || d.Settings.CheckInterval != 5 || !slices.Equal(d.Hosts[0].Ports, []int{3389}) || d.Hosts[0].SSHPort != 22 || d.Settings.Broadcasts[0] != "10.0.0.255" {
		t.Fatalf("%+v %v", d, err)
	}
}

func TestSudoPassword(t *testing.T) {
	f := newFakeHost(t, "admin", "secret", 0)
	s := svc(t)
	s.ping = f.ping
	c, err := s.SaveCredential(Credential{Username: "admin"}, "secret", true, "root-pw", true)
	if err != nil || !c.HasSudo {
		t.Fatal(c, err)
	}
	c.HasSudo = false // renaming without new passwords must not drop sudo
	c.Name = "neu"
	if c, _ = s.SaveCredential(c, "", false, "", false); !c.HasSudo {
		t.Fatal("sudo password lost")
	}
	h, _ := s.SaveHost(Host{Name: "x", MAC: "001122334455", Address: "127.0.0.1", Ports: []int{}, OS: "linux", CredentialID: c.ID, SSHPort: f.port})
	p := s.PrepareShutdown([]string{h.ID})[0]
	s.ShutdownHosts(map[string]string{h.ID: p.Fingerprint}, false)
	waitState(t, s, h.ID, "offline")
	if f.stdin.Load() != "root-pw\n" {
		t.Fatalf("sudo got %q", f.stdin.Load())
	}
	if b, _ := os.ReadFile(s.path); strings.Contains(string(b), "root-pw") {
		t.Fatal("sudo password is in hosts.json")
	}
	for _, x := range []struct {
		c    Credential
		cmd  string
		sudo bool
	}{{Credential{Username: "a", KeyPath: "k"}, "LC_ALL=C sudo -n /sbin/shutdown -h now", false},
		{Credential{Username: "a", KeyPath: "k", HasSudo: true}, "LC_ALL=C sudo -k -S -p '' /sbin/shutdown -h now", true}} {
		if cmd, sudo := shutdownCommand("linux", x.c, false); cmd != x.cmd || sudo != x.sudo {
			t.Fatal(cmd, sudo)
		}
	}
}

func TestWinRM(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", "Negotiate")
		w.WriteHeader(401)
	}))
	defer srv.Close()
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	s := svc(t)
	s.ping = (&fakeHost{}).ping
	c, _ := s.SaveCredential(Credential{Username: "admin"}, "secret", true, "", false)
	h, err := s.SaveHost(Host{Name: "x", MAC: "001122334455", Address: "127.0.0.1", Ports: []int{}, OS: "windows", CredentialID: c.ID, SSHPort: port})
	if err != nil || h.Method != "winrm" {
		t.Fatal(h, err)
	}
	if p := s.PrepareShutdown([]string{h.ID})[0]; p.State != "ok" {
		t.Fatal(p)
	}
	if err := runWinRM(context.Background(), "127.0.0.1", port, "admin", "x", "shutdown /s /t 0"); err == nil {
		t.Fatal("sign-in without NTLM must fail")
	}
	var got atomic.Value
	s.winrm = func(_ context.Context, host string, p int, user, pass, cmd string) error {
		got.Store(fmt.Sprint(host, p == port, user, pass, cmd))
		srv.Listener.Close()
		return nil
	}
	s.ShutdownHosts(map[string]string{h.ID: ""}, false)
	waitState(t, s, h.ID, "offline")
	if want := fmt.Sprint("127.0.0.1", true, "admin", "secret", "shutdown /s /t 0"); got.Load() != want {
		t.Fatal(got.Load())
	}
	if p := s.PrepareShutdown([]string{h.ID})[0]; p.State != "error" || !strings.Contains(p.Text, "not reachable") {
		t.Fatal(p)
	}
}

func TestSetMethod(t *testing.T) {
	for _, c := range []struct {
		in     Host
		method string
		port   int
	}{{Host{OS: "windows", SSHPort: 22}, "winrm", 5985}, {Host{OS: "windows", SSHPort: 22, HostKey: "x"}, "ssh", 22},
		{Host{OS: "windows", Method: "ssh", SSHPort: 22}, "ssh", 22}, {Host{OS: "linux", SSHPort: 22}, "ssh", 22}, {Host{}, "ssh", 22}} {
		h := c.in
		if setMethod(&h); h.Method != c.method || h.SSHPort != c.port {
			t.Errorf("%+v => %+v", c.in, h)
		}
	}
}
