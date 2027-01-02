package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

const testPassword = "correct horse"

func testServer(t *testing.T) (*httptest.Server, *server, string) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "hosts.json"), []byte(`{"version":2,"settings":{"broadcasts":["127.0.0.1"],"wakeTimeout":10,"checkInterval":0}}`), 0o600)
	cfg := newConfigFile(dir)
	if err := cfg.set(func(c *config) { c.Hash = hashPassword(testPassword) }); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s, err := newServer(ctx, dir, cfg)
	if err != nil {
		t.Fatal(err)
	}
	h := httptest.NewTLSServer(s.handler())
	t.Cleanup(func() { cancel(); h.CloseClientConnections(); h.Close() })
	return h, s, dir
}

func browser(h *httptest.Server) *http.Client { return browserFor(h.Client().Transport) }

func browserFor(tr http.RoundTripper) *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Transport: tr, Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func post(t *testing.T, c *http.Client, to, body string) (int, string) {
	t.Helper()
	r, err := c.Post(to, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	return r.StatusCode, string(b)
}

func signIn(t *testing.T, c *http.Client, to, pw string) string {
	t.Helper()
	b, _ := json.Marshal(map[string]string{"user": "admin", "password": pw})
	_, s := post(t, c, to+"/login", string(b))
	return s
}

func TestNothingWithoutSignIn(t *testing.T) {
	h, _, _ := testServer(t)
	c := browser(h)
	for m := range methods {
		if st, _ := post(t, c, h.URL+"/call/"+m, "[]"); st != 401 {
			t.Errorf("%s: %d", m, st)
		}
	}
	for _, p := range []string{"/password", "/sshkey", "/certificate", "/certificate/reset"} {
		if st, _ := post(t, c, h.URL+p, "{}"); st != 401 {
			t.Errorf("%s: %d", p, st)
		}
	}
	for p, want := range map[string]int{"/": 303, "/events": 401, "/session": 401, "/certificate": 401, "/login": 200, "/style.css": 200, "/web.js": 200, "/hosts.json": 404, "/embed.go": 404} {
		r, err := c.Get(h.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != want {
			t.Errorf("%s: %d, want %d", p, r.StatusCode, want)
		}
		if r.Header.Get("Content-Security-Policy") == "" {
			t.Errorf("%s: no CSP", p)
		}
	}
	req, _ := http.NewRequest("GET", h.URL+"/session", nil)
	req.Header.Set("Cookie", cookieName+"=")
	if r, _ := c.Do(req); r.StatusCode != 401 {
		t.Error("empty cookie accepted")
	}
}

func TestSession(t *testing.T) {
	h, s, _ := testServer(t)
	a, b := browser(h), browser(h)
	if got := signIn(t, a, h.URL, "wrong"); !strings.Contains(got, "Wrong user name or password") {
		t.Fatal(got)
	}
	r, err := a.Post(h.URL+"/login", "application/json", strings.NewReader(`{"user":"admin","password":"`+testPassword+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	k := r.Cookies()[0]
	if !k.Secure || !k.HttpOnly || k.SameSite != http.SameSiteStrictMode || k.Path != "/" || k.Domain != "" {
		t.Errorf("cookie: %+v", k)
	}
	if st, got := post(t, a, h.URL+"/call/GetState", "[]"); st != 200 || !strings.Contains(got, `"hosts":[]`) {
		t.Fatal(st, got)
	}
	// methods that are not listed, wrong input
	for m, want := range map[string]int{"WriteBackupFile": 404, "Nope": 404, "SaveHost": 400} {
		if st, _ := post(t, a, h.URL+"/call/"+m, `[]`); st != want {
			t.Errorf("%s: %d", m, st)
		}
	}
	// other websites
	req, _ := http.NewRequest("POST", h.URL+"/call/GetState", strings.NewReader("[]"))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.example")
	if r, _ := a.Do(req); r.StatusCode != 403 {
		t.Errorf("cross origin: %d", r.StatusCode)
	}
	if r, _ := a.Post(h.URL+"/call/GetState", "text/plain", strings.NewReader("[]")); r.StatusCode != 415 {
		t.Errorf("text/plain: %d", r.StatusCode)
	}
	// new password: this browser stays signed in, the other one does not
	signIn(t, b, h.URL, testPassword)
	for body, want := range map[string]string{`{"old":"x","new":"new password 1"}`: "Wrong user", `{"old":"` + testPassword + `","new":""}`: "enter a password"} {
		if _, got := post(t, a, h.URL+"/password", body); !strings.Contains(got, want) {
			t.Error(got)
		}
	}
	if _, got := post(t, a, h.URL+"/password", `{"old":"`+testPassword+`","new":"new password 1"}`); strings.Contains(got, "error") {
		t.Fatal(got)
	}
	if st, _ := post(t, a, h.URL+"/call/GetState", "[]"); st != 200 {
		t.Error("own session ended", st)
	}
	if st, _ := post(t, b, h.URL+"/call/GetState", "[]"); st != 401 {
		t.Error("other session still valid", st)
	}
	// expiry and sign-out
	s.auth.now = func() time.Time { return time.Now().Add(idleTime + time.Minute) }
	if st, _ := post(t, a, h.URL+"/call/GetState", "[]"); st != 401 {
		t.Error("no expiry", st)
	}
	s.auth.now = time.Now
	signIn(t, a, h.URL, "new password 1")
	home, _ := url.Parse(h.URL)
	u := a.Jar.Cookies(home)
	post(t, a, h.URL+"/logout", "{}")
	req, _ = http.NewRequest("GET", h.URL+"/session", nil)
	req.AddCookie(u[0])
	if r, _ := h.Client().Do(req); r.StatusCode != 401 {
		t.Error("old cookie valid after sign-out")
	}
}

func TestLock(t *testing.T) {
	h, s, _ := testServer(t)
	c := browser(h)
	for range freeTries {
		if got := signIn(t, c, h.URL, "wrong"); !strings.Contains(got, "Wrong user") {
			t.Fatal(got)
		}
	}
	if got := signIn(t, c, h.URL, testPassword); !strings.Contains(got, "Too many attempts") {
		t.Fatal("not locked: ", got)
	}
	s.auth.now = func() time.Time { return time.Now().Add(61 * time.Second) }
	if got := signIn(t, c, h.URL, testPassword); strings.Contains(got, "error") {
		t.Fatal("still locked: ", got)
	}
}

func TestEvents(t *testing.T) {
	h, _, _ := testServer(t)
	c := browser(h)
	signIn(t, c, h.URL, testPassword)
	r, err := c.Get(h.URL + "/events")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	lines := make(chan string, 100)
	go func() {
		for sc := bufio.NewScanner(r.Body); sc.Scan(); {
			lines <- sc.Text()
		}
		close(lines)
	}()
	wait := func(want string) {
		t.Helper()
		for limit := time.After(5 * time.Second); ; {
			select {
			case l, ok := <-lines:
				if !ok {
					t.Fatalf("stream ended, %q missing", want)
				}
				if strings.Contains(l, want) {
					return
				}
			case <-limit:
				t.Fatalf("%q missing", want)
			}
		}
	}
	wait("ewake")
	_, got := post(t, c, h.URL+"/call/SaveHost", `[{"name":"pc1","mac":"00:11:22:33:44:55","address":"127.0.0.1","ports":[]}]`)
	wait(`"reload":true`)
	var res struct{ Result struct{ ID string } }
	json.Unmarshal([]byte(got), &res)
	post(t, c, h.URL+"/call/CheckHosts", `[["`+res.Result.ID+`"]]`)
	wait(`"state":"online"`) // real ping to 127.0.0.1
}

func TestSSHKey(t *testing.T) {
	h, _, dir := testServer(t)
	c := browser(h)
	signIn(t, c, h.URL, testPassword)
	if _, got := post(t, c, h.URL+"/sshkey", "no key"); !strings.Contains(got, "not a private SSH key") {
		t.Fatal(got)
	}
	_, priv, _ := ed25519.GenerateKey(nil)
	for _, pass := range []string{"", "secret"} {
		var b *pem.Block
		if pass == "" {
			b, _ = ssh.MarshalPrivateKey(priv, "")
		} else {
			b, _ = ssh.MarshalPrivateKeyWithPassphrase(priv, "", []byte(pass))
		}
		var up struct{ Result, Error string }
		_, got := post(t, c, h.URL+"/sshkey", string(pem.EncodeToMemory(b)))
		if json.Unmarshal([]byte(got), &up); filepath.Dir(up.Result) != filepath.Join(dir, "keys") {
			t.Fatal(got)
		}
		p, _ := json.Marshal(up.Result)
		_, got = post(t, c, h.URL+"/call/SaveCredential", `[{"name":"n","username":"root","keyPath":`+string(p)+`},"`+pass+`",true,"",false]`)
		var cred struct{ Result struct{ ID string } }
		if json.Unmarshal([]byte(got), &cred); cred.Result.ID == "" {
			t.Fatal(got)
		}
		post(t, c, h.URL+"/call/DeleteCredential", `["`+cred.Result.ID+`"]`)
		if _, err := os.Stat(up.Result); err == nil {
			t.Error("key file kept after its credentials were deleted")
		}
	}
}

func TestMethodList(t *testing.T) {
	h, s, _ := testServer(t)
	_ = h
	b, err := os.ReadFile("../../frontend/app.js")
	if err != nil {
		t.Fatal(err)
	}
	used := map[string]bool{}
	for _, m := range regexp.MustCompile(`\bapi\.(\w+)\(`).FindAllStringSubmatch(string(b), -1) {
		used[m[1]] = true
		if _, ok := methods[m[1]]; !ok {
			t.Errorf("app.js uses %s", m[1])
		}
	}
	for m := range methods {
		if !reflect.ValueOf(s.svc).MethodByName(m).IsValid() {
			t.Errorf("%s does not exist", m)
		}
		if !used[m] && m != "CreateBackup" { // web.js
			t.Errorf("%s is not used", m)
		}
	}
}

func TestCertificate(t *testing.T) {
	dir := t.TempDir()
	s, err := newCerts(dir, newConfigFile(dir))
	if err != nil {
		t.Fatal(err)
	}
	first := s.fingerprint()
	if s2, err := newCerts(dir, newConfigFile(dir)); err != nil || s2.fingerprint() != first {
		t.Fatal("not kept", err)
	}
	leaf := s.cur.Leaf
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: "localhost"}); err != nil {
		t.Error(err)
	}
	with := func(cert, key string) *configFile {
		f := newConfigFile(t.TempDir())
		f.set(func(c *config) { c.Cert, c.Key = cert, key })
		return f
	}
	// own certificate, replaced while running
	otherDir := t.TempDir()
	other, _ := newCerts(otherDir, newConfigFile(otherDir))
	own, err := newCerts(dir, with(s.cert, s.key))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range [][2]string{{other.key, s.key}, {other.cert, s.cert}} {
		b, _ := os.ReadFile(p[0])
		os.WriteFile(p[1], b, 0o600)
		os.Chtimes(p[1], time.Now(), time.Now().Add(time.Second))
		if _, err := own.get(nil); err != nil { // key and certificate do not match in between
			t.Error(err)
		}
	}
	if own.fingerprint() != other.fingerprint() {
		t.Error("new certificate not used")
	}
	if _, err := newCerts(dir, with(s.cert, "")); err == nil {
		t.Error("certificate without key accepted")
	}
}

// The complete server with its own certificate; nothing over plain HTTP.
func TestServe(t *testing.T) {
	dir := t.TempDir()
	if err := serve(t.Context(), dir); err == nil || !strings.Contains(err.Error(), "no password") {
		t.Fatal(err)
	}
	newConfigFile(dir).set(func(c *config) { c.Listen, c.Hash = "127.0.0.1:18443", hashPassword(testPassword) })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, dir) }()
	c := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	if err := answers("127.0.0.1:18443"); err != nil {
		t.Fatal(err)
	}
	r, err := c.Get("https://127.0.0.1:18443/login")
	if err != nil || r.StatusCode != 200 {
		t.Fatal(r, err)
	}
	r.Body.Close()
	if r, err = c.Get("http://127.0.0.1:18443/login"); err == nil && r.StatusCode != 400 {
		t.Error("plain HTTP answered", r.StatusCode)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("does not stop")
	}
}

func TestPassword(t *testing.T) {
	p := newPassword()
	if h := hashPassword(p); !checkPassword(h, p) || checkPassword(h, p+"x") || checkPassword("", "") || bytes.Contains([]byte(h), []byte(p)) {
		t.Fatal(p, h)
	}
	if len(p) != 23 || checkNewPassword(p) != nil {
		t.Fatal(p)
	}
}
