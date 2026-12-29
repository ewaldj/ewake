package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	cookieName  = "__Host-ewake" // the prefix makes browsers insist on Secure and Path=/
	idleTime    = 12 * time.Hour
	sessionTime = 7 * 24 * time.Hour
	freeTries   = 5
)

type session struct {
	created, used time.Time
	hash          string // a new password ends all sessions
}

type tries struct {
	n           int
	last, until time.Time
}

type auth struct {
	cfg      *configFile
	now      func() time.Time
	hashing  sync.Mutex // one check at a time: limits memory and guessing speed
	mu       sync.Mutex
	sessions map[string]*session
	tries    map[string]*tries
}

func newAuth(cfg *configFile) *auth {
	return &auth{cfg: cfg, now: time.Now, sessions: map[string]*session{}, tries: map[string]*tries{}}
}

// peer is the address for the limit; for IPv6 the /64 network counts.
func peer(r *http.Request) string {
	a, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	ip := a.Addr().Unmap().WithZone("")
	if ip.Is6() {
		p, _ := ip.Prefix(64)
		return p.String()
	}
	return ip.String()
}

// attempt counts before the check, so parallel requests do not get extra tries.
func (a *auth) attempt(who string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	for k, t := range a.tries {
		if now.Sub(t.last) > time.Hour {
			delete(a.tries, k)
		}
	}
	t := a.tries[who]
	if t == nil {
		t = &tries{}
		a.tries[who] = t
	}
	if w := t.until.Sub(now); w > 0 {
		return fmt.Errorf("Too many attempts, please wait %d s", int(w.Seconds())+1)
	}
	t.n++
	t.last = now
	if t.n >= freeTries {
		t.until = now.Add(min(15*time.Minute, time.Minute<<min(t.n-freeTries, 4)))
	}
	return nil
}

func (a *auth) verify(who, user, pw string) error {
	if err := a.attempt(who); err != nil {
		return err
	}
	c, err := a.cfg.get()
	if err != nil {
		return err
	}
	a.hashing.Lock()
	ok := checkPassword(c.Hash, pw)
	a.hashing.Unlock()
	if subtle.ConstantTimeCompare([]byte(user), []byte(c.User)) != 1 || !ok {
		return errors.New("Wrong user name or password")
	}
	a.mu.Lock()
	delete(a.tries, who)
	a.mu.Unlock()
	return nil
}

func (a *auth) start(w http.ResponseWriter) error {
	c, err := a.cfg.get()
	if err != nil {
		return err
	}
	b := make([]byte, 32)
	rand.Read(b)
	id, now := hex.EncodeToString(b), a.now()
	a.mu.Lock()
	for k, s := range a.sessions {
		if s.expired(now) || s.hash != c.Hash {
			delete(a.sessions, k)
		}
	}
	a.sessions[id] = &session{now, now, c.Hash}
	a.mu.Unlock()
	setCookie(w, id, int(sessionTime.Seconds()))
	return nil
}

func setCookie(w http.ResponseWriter, v string, age int) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: v, Path: "/", MaxAge: age, Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
}

func (s *session) expired(now time.Time) bool {
	return now.Sub(s.used) > idleTime || now.Sub(s.created) > sessionTime
}

// valid checks the session of a request; touch extends it.
func (a *auth) valid(r *http.Request, touch bool) bool {
	k, err := r.Cookie(cookieName)
	if err != nil {
		return false
	}
	c, err := a.cfg.get()
	if err != nil {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	s, now := a.sessions[k.Value], a.now()
	if s == nil {
		return false
	}
	if s.expired(now) || s.hash != c.Hash {
		delete(a.sessions, k.Value)
		return false
	}
	if touch {
		s.used = now
	}
	return true
}

func (a *auth) end(w http.ResponseWriter, r *http.Request) {
	if k, err := r.Cookie(cookieName); err == nil {
		a.mu.Lock()
		delete(a.sessions, k.Value)
		a.mu.Unlock()
	}
	setCookie(w, "", -1)
}

func checkNewPassword(pw string) error {
	if utf8.RuneCountInString(pw) < minPassword {
		return fmt.Errorf("Please choose a password with at least %d characters", minPassword)
	}
	if len(pw) > 1000 {
		return errors.New("The password is too long")
	}
	return nil
}
