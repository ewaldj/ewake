package core

import (
	"os"
	"testing"
)

// Briefly writes to the real key store, so only with EWAKE_TEST_KEYCHAIN=1.
func TestOSSecrets(t *testing.T) {
	if os.Getenv("EWAKE_TEST_KEYCHAIN") == "" {
		t.Skip("EWAKE_TEST_KEYCHAIN not set")
	}
	s, id := osSecrets{}, "test-"+newID()
	defer s.Delete(id)
	for _, v := range []string{"first", "second ü"} {
		if err := s.Set(id, v); err != nil {
			t.Fatal(err)
		}
		if got, err := s.Get(id); err != nil || got != v {
			t.Fatal(got, err)
		}
	}
	if err := s.Delete(id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(id); err == nil {
		t.Fatal("not deleted")
	}
}
