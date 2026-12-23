package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// Secrets stores passwords in the key store of the operating system.
// hosts.json never contains a password.
type Secrets interface {
	Set(id, value string) error
	Get(id string) (string, error)
	Delete(id string) error
}

// MemorySecrets is for tests and the dev server only.
type MemorySecrets struct{ m sync.Map }

func (s *MemorySecrets) Set(id, v string) error { s.m.Store(id, v); return nil }
func (s *MemorySecrets) Delete(id string) error { s.m.Delete(id); return nil }
func (s *MemorySecrets) Get(id string) (string, error) {
	if v, ok := s.m.Load(id); ok {
		return v.(string), nil
	}
	return "", errors.New("No password stored")
}

// UseSecrets (not a UI call) replaces the key store.
func UseSecrets(s *Service, sec Secrets) { s.secrets = sec }

type Credential struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Username string `json:"username"`
	KeyPath  string `json:"keyPath"` // private SSH key; empty = password
	HasSudo  bool   `json:"hasSudo"` // separate sudo password stored (Linux only)
}

// SaveCredential stores a profile. secret is only applied if setSecret is
// set (otherwise the previous one is kept), same for sudo.
func (s *Service) SaveCredential(c Credential, secret string, setSecret bool, sudo string, setSudo bool) (Credential, error) {
	c.Name, c.Username, c.KeyPath = strings.TrimSpace(c.Name), strings.TrimSpace(c.Username), strings.TrimSpace(c.KeyPath)
	if c.Username == "" {
		return c, errors.New("Please enter a user name")
	}
	if c.Name == "" {
		c.Name = c.Username
	}
	if c.KeyPath != "" {
		if _, err := os.Stat(c.KeyPath); err != nil {
			return c, fmt.Errorf("Key file not found: %s", c.KeyPath)
		}
	}
	isNew := c.ID == ""
	if isNew {
		c.ID = newID()
		if c.KeyPath == "" && secret == "" {
			return c, errors.New("Please enter a password or choose a key file")
		}
		setSecret = true
	}
	if setSecret {
		if err := s.secrets.Set(c.ID, secret); err != nil {
			return c, fmt.Errorf("The password could not be stored securely: %w", err)
		}
	}
	if setSudo {
		c.HasSudo = sudo != ""
		var err error
		if c.HasSudo {
			err = s.secrets.Set(sudoKey(c.ID), sudo)
		} else {
			err = s.secrets.Delete(sudoKey(c.ID))
		}
		if err != nil {
			if isNew {
				s.secrets.Delete(c.ID)
			}
			return c, fmt.Errorf("The sudo password could not be stored securely: %w", err)
		}
	}
	err := s.change(func(d *data) error {
		if isNew {
			d.Credentials = append(d.Credentials, c)
			return nil
		}
		i := slices.IndexFunc(d.Credentials, func(o Credential) bool { return o.ID == c.ID })
		if i < 0 {
			return errors.New("Credentials not found")
		}
		if !setSudo {
			c.HasSudo = d.Credentials[i].HasSudo
		}
		d.Credentials[i] = c
		return nil
	})
	if err != nil && isNew {
		s.secrets.Delete(c.ID)
		s.secrets.Delete(sudoKey(c.ID))
	}
	return c, err
}

func sudoKey(id string) string { return id + ":sudo" }

func (s *Service) DeleteCredential(id string) error {
	err := s.change(func(d *data) error {
		n := 0
		for _, h := range d.Hosts {
			if h.CredentialID == id {
				n++
			}
		}
		if n > 0 {
			return fmt.Errorf("These credentials are still used by %d host(s)", n)
		}
		d.Credentials = slices.DeleteFunc(d.Credentials, func(c Credential) bool { return c.ID == id })
		return nil
	})
	if err != nil {
		return err
	}
	if err := errors.Join(s.secrets.Delete(id), s.secrets.Delete(sudoKey(id))); err != nil {
		return fmt.Errorf("The password could not be deleted from the key store: %w", err)
	}
	return nil
}

// Bulk sets properties of many hosts; only fields whose switch is set.
type Bulk struct {
	SetPorts     bool   `json:"setPorts"`
	Ports        []int  `json:"ports"`
	SetRemote    bool   `json:"setRemote"`
	OS           string `json:"os"`
	CredentialID string `json:"credentialId"`
	Method       string `json:"method"`
	SSHPort      int    `json:"sshPort"`
}

func (s *Service) UpdateHosts(ids []string, b Bulk) error {
	return s.change(func(d *data) error {
		for i := range d.Hosts {
			h := &d.Hosts[i]
			if !slices.Contains(ids, h.ID) {
				continue
			}
			if b.SetPorts {
				h.Ports = append([]int{}, b.Ports...)
			}
			if b.SetRemote {
				if h.SSHPort != b.SSHPort || h.Method != b.Method {
					h.HostKey = ""
				}
				h.OS, h.CredentialID, h.Method, h.SSHPort = b.OS, b.CredentialID, b.Method, b.SSHPort
			}
			if err := cleanRemote(d, h); err != nil {
				return err
			}
		}
		return nil
	})
}

// setMethod fills in method and port. Windows uses WinRM unless SSH was
// chosen or already confirmed earlier.
func setMethod(h *Host) {
	if h.OS != "windows" {
		h.Method = "ssh"
	} else if h.Method == "" {
		h.Method = "winrm"
		if h.HostKey != "" {
			h.Method = "ssh"
		} else if h.SSHPort == 22 {
			h.SSHPort = 0
		}
	}
	if h.SSHPort == 0 {
		h.SSHPort = 22
		if h.Method == "winrm" {
			h.SSHPort = winrmPort
		}
	}
}

func cleanRemote(d *data, h *Host) error {
	var err error
	if h.Ports, err = cleanPorts(h.Ports); err != nil {
		return err
	}
	setMethod(h)
	if h.Method != "ssh" && h.Method != "winrm" {
		return errors.New("Unknown method")
	}
	if h.SSHPort < 1 || h.SSHPort > 65535 {
		return fmt.Errorf("Invalid port %d", h.SSHPort)
	}
	if h.OS != "" && h.OS != "windows" && h.OS != "linux" {
		return errors.New("Unknown operating system")
	}
	if h.CredentialID != "" && !slices.ContainsFunc(d.Credentials, func(c Credential) bool { return c.ID == h.CredentialID }) {
		return errors.New("Credentials not found")
	}
	return nil
}

// Precheck is the result of checking a host before shutdown.
type Precheck struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	State       string `json:"state"` // ok | new | changed | error
	Fingerprint string `json:"fingerprint"`
	Method      string `json:"method"`
	Text        string `json:"text"`
}

type remoteJob struct {
	host   Host
	cred   Credential
	target string
	err    string
}

func (s *Service) remoteJobs(ids []string) []remoteJob {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []remoteJob
	for _, h := range s.d.Hosts {
		if !slices.Contains(ids, h.ID) {
			continue
		}
		j := remoteJob{host: h, target: checkTarget(h.Address, h.Name)}
		i := slices.IndexFunc(s.d.Credentials, func(c Credential) bool { return c.ID == h.CredentialID })
		switch {
		case h.OS == "":
			j.err = "No operating system selected"
		case i < 0:
			j.err = "No credentials assigned"
		case j.target == "":
			j.err = "No IP/DNS stored"
		default:
			j.cred = s.d.Credentials[i]
			if h.Method == "winrm" && j.cred.KeyPath != "" {
				j.err = "WinRM needs credentials with a password, not with an SSH key"
			}
		}
		out = append(out, j)
	}
	return out
}

func (j remoteJob) addr() string { return net.JoinHostPort(j.target, strconv.Itoa(j.host.SSHPort)) }

var errKeyOnly = errors.New("key read only")

func explainDial(err error, addr string) string {
	var ne net.Error
	var de *net.DNSError
	switch {
	case errors.As(err, &de):
		return fmt.Sprintf("DNS: %s not found", de.Name)
	case errors.As(err, &ne) && ne.Timeout():
		return fmt.Sprintf("SSH is not reachable (%s)", addr)
	case strings.Contains(err.Error(), "refused"):
		return fmt.Sprintf("No SSH service on %s", addr)
	case strings.Contains(err.Error(), "unable to authenticate"):
		return "Sign-in refused"
	}
	return "SSH: " + err.Error()
}

// dialSSH also limits the handshake, not only the TCP connect.
func dialSSH(ctx context.Context, addr string, cfg *ssh.ClientConfig) (*ssh.Client, error) {
	d := net.Dialer{Timeout: 5 * time.Second}
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	c.SetDeadline(time.Now().Add(20 * time.Second))
	cc, ch, rq, err := ssh.NewClientConn(c, addr, cfg)
	if err != nil {
		c.Close()
		return nil, err
	}
	return ssh.NewClient(cc, ch, rq), nil
}

// PrepareShutdown checks the services and reads SSH fingerprints without sending credentials.
func (s *Service) PrepareShutdown(ids []string) []Precheck {
	jobs := s.remoteJobs(ids)
	out := make([]Precheck, len(jobs))
	lim := make(chan struct{}, 32)
	var wg sync.WaitGroup
	for i, j := range jobs {
		out[i] = Precheck{ID: j.host.ID, Name: j.host.Name, State: "error", Text: j.err, Method: j.host.Method}
		if j.err != "" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			lim <- struct{}{}
			defer func() { <-lim }()
			p := &out[i]
			if j.host.Method == "winrm" {
				if err := checkWinRM(context.Background(), j.addr()); err != nil {
					p.Text = err.Error()
				} else {
					p.State, p.Text = "ok", "Ready (WinRM)"
				}
				return
			}
			_, err := dialSSH(context.Background(), j.addr(), &ssh.ClientConfig{User: "ewake",
				HostKeyCallback: func(_ string, _ net.Addr, k ssh.PublicKey) error {
					p.Fingerprint = ssh.FingerprintSHA256(k)
					return errKeyOnly
				}})
			switch {
			case p.Fingerprint == "":
				p.Text = explainDial(err, j.addr())
			case j.host.HostKey == "":
				p.State, p.Text = "new", "First contact"
			case j.host.HostKey == p.Fingerprint:
				p.State, p.Text = "ok", "Known"
			default:
				p.State, p.Text = "changed", "Warning: different key than last time"
			}
		}()
	}
	wg.Wait()
	return out
}

// ShutdownHosts shuts hosts down. accepted holds the fingerprint confirmed by
// the user for each host; a different one aborts the connection before
// credentials are sent.
func (s *Service) ShutdownHosts(accepted map[string]string, force bool) (int, error) {
	ids := []string{}
	for id := range accepted {
		ids = append(ids, id)
	}
	if err := s.change(func(d *data) error {
		for i := range d.Hosts {
			if fp := accepted[d.Hosts[i].ID]; fp != "" {
				d.Hosts[i].HostKey = fp
			}
		}
		return nil
	}); err != nil {
		return 0, err
	}
	jobs := s.remoteJobs(ids)
	lim := make(chan struct{}, 16)
	timeout := s.timeout()
	for _, j := range jobs {
		ctx, finish := s.begin(j.host.ID)
		s.set(Status{j.host.ID, "stopping", "Shutting down …"})
		go func() {
			lim <- struct{}{}
			err := s.shutdown(ctx, j, force)
			<-lim
			if err != nil {
				finish(Status{j.host.ID, "error", fmt.Sprintf("Shutdown: %s", err)})
				return
			}
			finish(s.waitOffline(ctx, j, timeout))
		}()
	}
	return len(jobs), nil
}

func shutdownCommand(os string, c Credential, force bool) (cmd string, needSudo bool) {
	switch {
	case os == "windows" && force:
		return "shutdown /s /f /t 0", false
	case os == "windows": // any /t value above 0 would imply /f
		return "shutdown /s /t 0", false
	case c.Username == "root":
		return "/sbin/shutdown -h now", false
	case c.KeyPath != "" && !c.HasSudo: // never pass the key passphrase to sudo
		return "LC_ALL=C sudo -n /sbin/shutdown -h now", false
	}
	// -k: ignore cached credentials so that the password is always read
	return "LC_ALL=C sudo -k -S -p '' /sbin/shutdown -h now", true
}

func (s *Service) shutdown(ctx context.Context, j remoteJob, force bool) error {
	if j.err != "" {
		return errors.New(j.err)
	}
	if j.host.Method != "winrm" && j.host.HostKey == "" {
		return errors.New("The SSH fingerprint was not confirmed")
	}
	secret, err := s.secrets.Get(j.cred.ID)
	if err != nil && j.cred.KeyPath == "" {
		return fmt.Errorf("Password not readable: %w", err)
	}
	cmd, needSudo := shutdownCommand(j.host.OS, j.cred, force)
	if j.host.Method == "winrm" {
		return s.winrm(ctx, j.target, j.host.SSHPort, j.cred.Username, secret, cmd)
	}
	sudoPass := secret
	if needSudo && j.cred.HasSudo {
		if sudoPass, err = s.secrets.Get(sudoKey(j.cred.ID)); err != nil {
			return fmt.Errorf("sudo password not readable: %w", err)
		}
	}
	var auth []ssh.AuthMethod
	if j.cred.KeyPath != "" {
		pem, err := os.ReadFile(j.cred.KeyPath)
		if err != nil {
			return err
		}
		var signer ssh.Signer
		if secret != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase(pem, []byte(secret))
		} else {
			signer, err = ssh.ParsePrivateKey(pem)
		}
		if err != nil {
			return fmt.Errorf("Key file: %w", err)
		}
		auth = append(auth, ssh.PublicKeys(signer))
	} else {
		auth = append(auth, ssh.Password(secret), ssh.KeyboardInteractive(func(_, _ string, qs []string, echo []bool) ([]string, error) {
			a := make([]string, len(qs))
			for i := range qs {
				if !echo[i] {
					a[i] = secret
				}
			}
			return a, nil
		}))
	}
	cl, err := dialSSH(ctx, j.addr(), &ssh.ClientConfig{User: j.cred.Username, Auth: auth,
		HostKeyCallback: func(_ string, _ net.Addr, k ssh.PublicKey) error {
			if ssh.FingerprintSHA256(k) != j.host.HostKey {
				return errors.New("The SSH key of the host has changed")
			}
			return nil
		}})
	if err != nil {
		return errors.New(explainDial(err, j.addr()))
	}
	defer cl.Close()
	sess, err := cl.NewSession()
	if err != nil {
		return err
	}
	defer sess.Close()
	if needSudo {
		sess.Stdin = strings.NewReader(sudoPass + "\n")
	}
	var out limited
	sess.Stdout, sess.Stderr = &out, &out
	if err := sess.Start(cmd); err != nil {
		return fmt.Errorf("The command was not accepted: %w", err)
	}
	var exit *ssh.ExitError
	if err := sess.Wait(); errors.As(err, &exit) && exit.Signal() == "" {
		if t := out.String(); j.host.OS == "linux" {
			switch {
			case strings.Contains(t, "incorrect password"), strings.Contains(t, "try again"):
				return errors.New("Wrong sudo password")
			case strings.Contains(t, "password is required"):
				return errors.New("sudo requires a password; please add it to the credentials")
			case strings.Contains(t, "not in the sudoers"), strings.Contains(t, "not allowed to"):
				return errors.New("The user is not allowed to run shutdown with sudo")
			}
		}
		return exitText(out.String(), exit.ExitStatus())
	}
	// Other errors are normal: the host closes the connection while shutting down.
	// waitOffline shows whether it really goes down.
	return nil
}

// limited keeps only the start of the output; stdout and stderr
// write concurrently.
type limited struct {
	mu sync.Mutex
	b  []byte
}

var _ io.Writer = (*limited)(nil)

func (l *limited) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if n := 2000 - len(l.b); n > 0 {
		l.b = append(l.b, p[:min(n, len(p))]...)
	}
	return len(p), nil
}

func (l *limited) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.ToValidUTF8(string(l.b), "?")
}

// waitOffline reports "shut down" only after two failed checks.
func (s *Service) waitOffline(ctx context.Context, j remoteJob, timeout time.Duration) Status {
	end, misses := time.Now().Add(timeout), 0
	// The service was reachable a moment ago, so it counts as a sign of life even
	// if the host answers neither ping nor the configured ports.
	ports := append(slices.Clone(j.host.Ports), j.host.SSHPort)
	for {
		st := s.probe(ctx, j.host.ID, j.target, ports)
		if st.State == "offline" {
			misses++
		} else {
			misses = 0
		}
		if misses >= 2 {
			return Status{j.host.ID, "offline", "Shut down"}
		}
		if ctx.Err() != nil {
			return st
		}
		if time.Now().After(end) {
			return Status{j.host.ID, "error", fmt.Sprintf("Command sent, still reachable after %d s", int(timeout.Seconds()))}
		}
		select {
		case <-ctx.Done():
		case <-time.After(s.retry):
		}
	}
}
