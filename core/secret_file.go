package core

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// FileSecrets keeps passwords encrypted (AES-256-GCM) in secrets.json. The key
// is in secret.key next to it, because a service has no user who could enter
// one: whoever can read both files can read the passwords.
type FileSecrets struct {
	mu   sync.Mutex
	path string
	aead cipher.AEAD
	m    map[string][]byte // nonce + ciphertext
}

func OpenFileSecrets(dir string) (*FileSecrets, error) {
	s := &FileSecrets{path: filepath.Join(dir, "secrets.json"), m: map[string][]byte{}}
	b, err := os.ReadFile(s.path)
	if err == nil {
		err = json.Unmarshal(b, &s.m)
	}
	stored := err == nil && len(s.m) > 0
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("secrets.json: %w", err)
	}
	keyPath := filepath.Join(dir, "secret.key")
	key, err := os.ReadFile(keyPath)
	if errors.Is(err, os.ErrNotExist) && !stored { // a new key would make stored passwords useless
		key = make([]byte, 32)
		rand.Read(key)
		err = writeNew(keyPath, key)
	}
	if err != nil {
		return nil, fmt.Errorf("secret.key: %w", err)
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("secret.key: %d bytes instead of 32", len(key))
	}
	c, err := aes.NewCipher(key)
	if err == nil {
		s.aead, err = cipher.NewGCM(c)
	}
	return s, err
}

func writeNew(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

// The ID is authenticated as well, so entries cannot be swapped in the file.
func (s *FileSecrets) Set(id, v string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	nonce := make([]byte, s.aead.NonceSize())
	rand.Read(nonce)
	return s.replace(id, s.aead.Seal(nonce, nonce, []byte(v), []byte(id)))
}

func (s *FileSecrets) Get(id string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, n := s.m[id], s.aead.NonceSize()
	if len(b) < n {
		return "", errors.New("No password stored")
	}
	v, err := s.aead.Open(nil, b[:n], b[n:], []byte(id))
	if err != nil {
		return "", errors.New("The stored password cannot be decrypted")
	}
	return string(v), nil
}

func (s *FileSecrets) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m[id] == nil {
		return nil
	}
	return s.replace(id, nil)
}

// replace keeps the old value if saving fails.
func (s *FileSecrets) replace(id string, b []byte) error {
	old := s.m[id]
	if s.m[id] = b; b == nil {
		delete(s.m, id)
	}
	err := WriteJSON(s.path, s.m)
	if err != nil {
		if s.m[id] = old; old == nil {
			delete(s.m, id)
		}
	}
	return err
}
