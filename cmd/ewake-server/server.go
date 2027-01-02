package main

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/ewaldj/ewake/core"
	"github.com/ewaldj/ewake/frontend"
	"golang.org/x/crypto/ssh"
)

//go:embed web
var web embed.FS

// methods lists what the UI may call; true = changes data, other browsers reload.
var methods = map[string]bool{
	"GetState": false, "LocalBroadcasts": false, "ParseList": false, "CreateBackup": false, "CheckBackup": false,
	"WakeHosts": false, "WakeList": false, "CheckHosts": false, "PrepareShutdown": false, "ShutdownHosts": true,
	"SaveHost": true, "SaveGroup": true, "DeleteGroup": true, "DeleteHosts": true, "MoveHosts": true, "UpdateHosts": true,
	"ImportList": true, "SaveSettings": true, "SaveCredential": true, "DeleteCredential": true, "RestoreBackup": true,
}

var logged = map[string]bool{"WakeHosts": true, "WakeList": true, "ShutdownHosts": true, "DeleteHosts": true, "DeleteGroup": true, "RestoreBackup": true}

type server struct {
	svc   *core.Service
	auth  *auth
	certs *certs
	dir   string
	keys  string // folder for uploaded SSH keys
	mu    sync.Mutex
	subs  map[chan []byte]bool
}

func newServer(ctx context.Context, dir string, cfg *configFile) (*server, error) {
	svc, err := core.NewService(filepath.Join(dir, "hosts.json"))
	if err != nil {
		return nil, err
	}
	sec, err := core.OpenFileSecrets(dir)
	if err != nil {
		return nil, err
	}
	core.UseSecrets(svc, sec)
	ce, err := newCerts(dir, cfg)
	if err != nil {
		return nil, err
	}
	s := &server{svc: svc, auth: newAuth(cfg), certs: ce, dir: dir, keys: filepath.Join(dir, "keys"), subs: map[chan []byte]bool{}}
	core.Run(ctx, svc, func(st core.Status) { s.publish(st) })
	return s, nil
}

func (s *server) publish(v any) {
	b, _ := json.Marshal(v)
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.subs {
		select {
		case c <- b:
		default: // too slow: disconnect, the browser reconnects and loads everything
			delete(s.subs, c)
			close(c)
		}
	}
}

func (s *server) handler() http.Handler {
	mux := http.NewServeMux()
	private := func(f http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !s.auth.valid(r, true) {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			f(w, r)
		}
	}
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		if !s.auth.valid(r, true) {
			http.Redirect(w, r, "login", http.StatusSeeOther)
			return
		}
		b, _ := frontend.Files.ReadFile("index.html")
		t := strings.Replace(string(b), "</head>", "<link rel=\"icon\" href=\"icon.svg\">\n</head>", 1)
		t = strings.Replace(t, `<script src="app.js">`, "<script src=\"web.js\"></script>\n<script src=\"app.js\">", 1)
		html(w, t)
	})
	mux.HandleFunc("GET /login", func(w http.ResponseWriter, r *http.Request) {
		b, _ := web.ReadFile("web/login.html")
		html(w, strings.Replace(string(b), `data-lang=""`, `data-lang="`+s.svc.GetState().Settings.Language+`"`, 1))
	})
	// The pages contain no data and are public in the repository anyway.
	for _, f := range []string{"app.js", "lang.js", "style.css", "nelly.svg"} {
		mux.HandleFunc("GET /"+f, func(w http.ResponseWriter, r *http.Request) { http.ServeFileFS(w, r, frontend.Files, f) })
	}
	for _, f := range []string{"web.js", "login.js", "icon.svg"} {
		mux.HandleFunc("GET /"+f, func(w http.ResponseWriter, r *http.Request) { http.ServeFileFS(w, r, web, "web/"+f) })
	}
	mux.HandleFunc("POST /login", s.login)
	mux.HandleFunc("GET /session", private(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	mux.HandleFunc("POST /logout", func(w http.ResponseWriter, r *http.Request) { s.auth.end(w, r); reply(w, nil, nil) })
	mux.HandleFunc("POST /password", private(s.password))
	mux.HandleFunc("POST /sshkey", private(s.sshKey))
	mux.HandleFunc("GET /certificate", private(s.certInfo))
	mux.HandleFunc("POST /certificate", private(s.certInstall))
	mux.HandleFunc("POST /certificate/reset", private(s.certReset))
	mux.HandleFunc("POST /call/{method}", private(s.call))
	mux.HandleFunc("GET /events", s.events)

	return http.NewCrossOriginProtection().Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
		mux.ServeHTTP(w, r)
	}))
}

func html(w http.ResponseWriter, s string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	io.WriteString(w, s)
}

func reply(w http.ResponseWriter, v any, err error) {
	m := map[string]any{"result": v}
	if err != nil {
		m = map[string]any{"error": err.Error()}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(m)
}

// input reads the JSON body; on an error the reply is already sent.
func input(w http.ResponseWriter, r *http.Request, limit int64, v any) bool {
	if ct, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); ct != "application/json" {
		http.Error(w, "JSON expected", http.StatusUnsupportedMediaType)
		return false
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit)).Decode(v); err != nil {
		http.Error(w, "invalid input", http.StatusBadRequest)
		return false
	}
	return true
}

func (s *server) login(w http.ResponseWriter, r *http.Request) {
	var in struct{ User, Password string }
	if !input(w, r, 8<<10, &in) {
		return
	}
	err := s.auth.verify(peer(r), in.User, in.Password)
	if err != nil {
		log.Printf("sign-in failed for %.100q from %s: %v", in.User, r.RemoteAddr, err)
	} else {
		log.Printf("sign-in of %q from %s", in.User, r.RemoteAddr)
		err = s.auth.start(w)
	}
	reply(w, nil, err)
}

func (s *server) password(w http.ResponseWriter, r *http.Request) {
	var in struct{ Old, New string }
	if !input(w, r, 8<<10, &in) {
		return
	}
	err := checkNewPassword(in.New)
	if err == nil {
		c, _ := s.auth.cfg.get()
		err = s.auth.verify(peer(r), c.User, in.Old)
	}
	if err == nil {
		h := hashPassword(in.New)
		if err = s.auth.cfg.set(func(c *config) { c.Hash = h }); err != nil {
			err = fmt.Errorf("Saving failed: %w", err)
		}
	}
	if err == nil {
		log.Printf("password changed from %s", r.RemoteAddr)
		err = s.auth.start(w)
	}
	reply(w, nil, err)
}

func (s *server) call(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("method")
	changes, ok := methods[name]
	if !ok {
		http.NotFound(w, r)
		return
	}
	m := reflect.ValueOf(s.svc).MethodByName(name)
	var raw []json.RawMessage
	if !input(w, r, 32<<20, &raw) {
		return
	}
	in := make([]reflect.Value, len(raw))
	if len(raw) != m.Type().NumIn() {
		http.Error(w, "invalid input", http.StatusBadRequest)
		return
	}
	for i, a := range raw {
		v := reflect.New(m.Type().In(i))
		if err := json.Unmarshal(a, v.Interface()); err != nil {
			http.Error(w, "invalid input", http.StatusBadRequest)
			return
		}
		in[i] = v.Elem()
	}
	if logged[name] {
		log.Printf("%s from %s", name, r.RemoteAddr)
	}
	before := s.usedKeys()
	var result any
	var err error
	for _, o := range m.Call(in) {
		if e, ok := o.Interface().(error); ok {
			err = e
		} else if o.Type() != reflect.TypeFor[error]() {
			result = o.Interface()
		}
	}
	if name == "SaveCredential" || name == "DeleteCredential" {
		after := s.usedKeys()
		for p := range before {
			if !after[p] {
				os.Remove(p)
			}
		}
	}
	reply(w, result, err)
	if changes && err == nil {
		s.publish(map[string]bool{"reload": true})
	}
}

// usedKeys returns the uploaded SSH keys that credentials refer to.
func (s *server) usedKeys() map[string]bool {
	m := map[string]bool{}
	for _, c := range s.svc.GetState().Credentials {
		if c.KeyPath != "" && filepath.Dir(c.KeyPath) == s.keys {
			m[c.KeyPath] = true
		}
	}
	return m
}

// sshKey stores an uploaded key and returns its path for the credentials.
func (s *server) sshKey(w http.ResponseWriter, r *http.Request) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err == nil {
		_, err = ssh.ParseRawPrivateKey(b)
	}
	if _, locked := errors.AsType[*ssh.PassphraseMissingError](err); err != nil && !locked {
		reply(w, nil, errors.New("This is not a private SSH key in OpenSSH or PEM format"))
		return
	}
	id := make([]byte, 8)
	rand.Read(id)
	p := filepath.Join(s.keys, hex.EncodeToString(id)+".key")
	if err = os.MkdirAll(s.keys, 0o700); err == nil {
		err = os.WriteFile(p, b, 0o600)
	}
	if err != nil {
		err = fmt.Errorf("Saving failed: %w", err)
	}
	reply(w, p, err)
}

func (s *server) events(w http.ResponseWriter, r *http.Request) {
	if !s.auth.valid(r, false) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	c := make(chan []byte, 5000)
	s.mu.Lock()
	s.subs[c] = true
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.subs, c); s.mu.Unlock() }()
	rc := http.NewResponseController(w)
	rc.SetReadDeadline(time.Time{}) // the general limit would end the stream
	send := func(t string) bool {
		rc.SetWriteDeadline(time.Now().Add(30 * time.Second))
		_, err := io.WriteString(w, t)
		return errors.Join(err, rc.Flush()) == nil
	}
	w.Header().Set("Content-Type", "text/event-stream")
	alive := time.NewTicker(20 * time.Second)
	defer alive.Stop()
	for ok := send(": ewake\n\n"); ok; {
		select {
		case b, open := <-c:
			ok = open && s.auth.valid(r, false) && send("data: "+string(b)+"\n\n")
		case <-alive.C:
			ok = s.auth.valid(r, false) && send(": alive\n\n")
		case <-r.Context().Done():
			return
		}
	}
}

// serve runs until ctx ends.
func serve(ctx context.Context, dir string) error {
	cfg := newConfigFile(dir)
	c, err := cfg.get()
	if errors.Is(err, os.ErrNotExist) || err == nil && c.Hash == "" {
		return fmt.Errorf("no password set yet, run: ewake-server passwd -data %q", dir)
	}
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s, err := newServer(ctx, dir, cfg)
	if err != nil {
		return err
	}
	l, err := net.Listen("tcp", c.Listen)
	if err != nil {
		return err
	}
	h := &http.Server{Handler: s.handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 16 << 10,
		TLSConfig:   &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: s.certs.get},
		ErrorLog:    log.New(io.Discard, "", 0), // only failed handshakes, e.g. for a self-signed certificate
		BaseContext: func(net.Listener) context.Context { return ctx }}
	log.Printf("ewake-server %s on https://%s, data in %s", version(), l.Addr(), dir)
	log.Printf("certificate SHA-256 %s", s.certs.fingerprint())
	done := make(chan error, 1)
	go func() { done <- h.ServeTLS(l, "", "") }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		cancel()
		end, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		h.Shutdown(end)
		return h.Close()
	}
}
