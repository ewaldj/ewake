package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/ewaldj/ewake/core"
	"golang.org/x/crypto/argon2"
)

const minPassword = 10

type config struct {
	Listen string `json:"listen"`
	Cert   string `json:"cert"` // PEM files; empty = self-signed certificate in the data folder
	Key    string `json:"key"`
	User   string `json:"user"`
	Hash   string `json:"passwordHash"` // argon2id
}

// configFile re-reads server.json when it changes, so "ewake-server passwd"
// works without a restart.
type configFile struct {
	path string
	mu   sync.Mutex
	info os.FileInfo
	c    config
}

func newConfigFile(dir string) *configFile {
	return &configFile{path: filepath.Join(dir, "server.json"), c: config{Listen: ":8443", User: "admin"}}
}

func (f *configFile) get() (config, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fi, err := os.Stat(f.path)
	if err != nil {
		return f.c, err
	}
	if f.info != nil && os.SameFile(fi, f.info) && fi.ModTime().Equal(f.info.ModTime()) && fi.Size() == f.info.Size() {
		return f.c, nil
	}
	b, err := os.ReadFile(f.path)
	if err != nil {
		return f.c, err
	}
	c := config{Listen: ":8443", User: "admin"}
	if err := json.Unmarshal(b, &c); err != nil {
		return f.c, fmt.Errorf("server.json: %w", err)
	}
	f.c, f.info = c, fi
	return c, nil
}

func (f *configFile) set(change func(*config)) error {
	c, err := f.get()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	change(&c)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.info = nil
	return core.WriteJSON(f.path, c)
}

func hashPassword(pw string) string {
	salt := make([]byte, 16)
	rand.Read(salt)
	const m, t, p = 19 * 1024, 2, 1
	h := argon2.IDKey([]byte(pw), salt, t, m, p, 32)
	e := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s", m, t, p, e.EncodeToString(salt), e.EncodeToString(h))
}

func checkPassword(hash, pw string) bool {
	parts := strings.Split(hash, "$")
	if len(parts) != 6 || parts[1] != "argon2id" || parts[2] != "v=19" {
		return false
	}
	var m, t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil || t < 1 || p < 1 || m > 1<<20 || t > 100 {
		return false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[4])
	want, err2 := base64.RawStdEncoding.DecodeString(parts[5])
	if err1 != nil || err2 != nil || len(want) < 16 {
		return false
	}
	return subtle.ConstantTimeCompare(argon2.IDKey([]byte(pw), salt, t, m, p, uint32(len(want))), want) == 1
}

// newPassword has 100 bits, without characters that look alike.
func newPassword() string {
	const chars = "abcdefghijkmnpqrstuvwxyz23456789" // 32
	b := make([]byte, 20)
	rand.Read(b)
	s := ""
	for i, c := range b {
		if i > 0 && i%5 == 0 {
			s += "-"
		}
		s += string(chars[c%32])
	}
	return s
}
