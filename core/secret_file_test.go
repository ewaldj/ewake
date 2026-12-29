package core

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestFileSecrets(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenFileSecrets(dir)
	if err != nil {
		t.Fatal(err)
	}
	for id, v := range map[string]string{"a": "geheim-ü", "b": "", "a:sudo": "other-secret"} {
		if err := s.Set(id, v); err != nil {
			t.Fatal(err)
		}
	}
	if s, err = OpenFileSecrets(dir); err != nil {
		t.Fatal(err)
	}
	for id, v := range map[string]string{"a": "geheim-ü", "b": "", "a:sudo": "other-secret"} {
		if got, err := s.Get(id); err != nil || got != v {
			t.Fatalf("%s: %q %v", id, got, err)
		}
	}
	file := filepath.Join(dir, "secrets.json")
	b, _ := os.ReadFile(file)
	if bytes.Contains(b, []byte("secret")) || bytes.Contains(b, []byte("geheim")) {
		t.Fatal("password readable in the file")
	}
	if runtime.GOOS != "windows" {
		for _, f := range []string{"secrets.json", "secret.key"} {
			if fi, _ := os.Stat(filepath.Join(dir, f)); fi.Mode().Perm() != 0o600 {
				t.Errorf("%s: mode %v", f, fi.Mode())
			}
		}
	}
	s.m["b"] = s.m["a"] // swapped entry
	if _, err := s.Get("b"); err == nil {
		t.Fatal("swapped entry accepted")
	}
	if err := s.Delete("a"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get("a"); err == nil {
		t.Fatal("not deleted")
	}
	os.Remove(filepath.Join(dir, "secret.key"))
	if _, err := OpenFileSecrets(dir); err == nil {
		t.Fatal("new key created although passwords are stored")
	}
	if _, err := os.Stat(filepath.Join(dir, "secret.key")); err == nil {
		t.Fatal("key file was written")
	}
}
