package core

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBackupRestore(t *testing.T) {
	a := newService(t)
	a.secrets = &MemorySecrets{}
	c, err := a.SaveCredential(Credential{Username: "admin"}, "top-secret-pw", true, "", false)
	if err != nil {
		t.Fatal(err)
	}
	g, _ := a.SaveGroup(Group{Name: "Vienna"})
	h, err := a.SaveHost(Host{Name: "x", MAC: "001122334455", GroupID: g.ID, Address: "127.0.0.1", OS: "linux", CredentialID: c.ID})
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "b.json")
	if err := a.WriteBackupFile(p); err != nil {
		t.Fatal(err)
	}
	text, _ := ReadListFile(p)
	if strings.Contains(text, "top-secret-pw") {
		t.Fatal("password is in the backup")
	}
	if i, err := a.CheckBackup(text); err != nil || i.Hosts != 1 || i.Groups != 1 || i.Credentials != 1 || i.Created == "" {
		t.Fatal(i, err)
	}

	b := newService(t)
	b.SaveHost(Host{Name: "old", MAC: "001122334466", Address: "127.0.0.1"})
	kept, err := b.RestoreBackup(text)
	if err != nil {
		t.Fatal(err)
	}
	if st := b.GetState(); len(st.Hosts) != 1 || st.Hosts[0].ID != h.ID || st.Hosts[0].CredentialID != c.ID || st.Groups[0] != g {
		t.Fatalf("%+v", st)
	}
	if s, err := NewService(b.path); err != nil || len(s.d.Hosts) != 1 || s.d.Hosts[0].Name != "x" {
		t.Fatal("restore was not saved", err)
	}
	// The copy of the previous file brings the old state back.
	old, err := os.ReadFile(kept)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.RestoreBackup(string(old)); err != nil || b.GetState().Hosts[0].Name != "old" {
		t.Fatal("copy is not usable", err)
	}
}

func TestBackupInvalid(t *testing.T) {
	s := newService(t)
	s.SaveHost(Host{Name: "keep", MAC: "001122334455", Address: "127.0.0.1"})
	const set = `"settings":{"broadcasts":["10.0.0.255"],"wakeTimeout":180,"checkInterval":5}`
	for name, text := range map[string]string{
		"empty": "", "no JSON": "001122334455", "other JSON": `{"a":1}`, "list": `[]`,
		"other app":     `{"app":"x","version":2,"hosts":[],` + set + `}`,
		"newer":         `{"version":99,"hosts":[],` + set + `}`,
		"bad MAC":       `{"version":2,"hosts":[{"id":"a","mac":"zz"}],` + set + `}`,
		"duplicate MAC": `{"version":2,"hosts":[{"id":"a","mac":"001122334455"},{"id":"b","mac":"00:11:22:33:44:55"}],` + set + `}`,
		"duplicate ID":  `{"version":2,"hosts":[{"id":"a","mac":"001122334455"},{"id":"a","mac":"001122334456"}],` + set + `}`,
		"no group":      `{"version":2,"hosts":[{"id":"a","mac":"001122334455","groupId":"g"}],` + set + `}`,
		"cycle":         `{"version":2,"groups":[{"id":"a","parentId":"b","name":"a"},{"id":"b","parentId":"a","name":"b"}],"hosts":[],` + set + `}`,
		"no credential": `{"version":2,"hosts":[{"id":"a","mac":"001122334455","credentialId":"c"}],` + set + `}`,
		"bad settings":  `{"version":2,"hosts":[],"settings":{"wakeTimeout":1}}`,
	} {
		if _, err := s.RestoreBackup(text); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if m, _ := filepath.Glob(s.path + ".before-*"); len(m) != 0 || s.GetState().Hosts[0].Name != "keep" {
		t.Fatal("a rejected backup changed something")
	}
	if _, err := s.RestoreBackup(`{"version":2,"hosts":null,"groups":null,` + set + `}`); err != nil {
		t.Fatal(err)
	}
	if st := s.GetState(); st.Hosts == nil || st.Groups == nil || st.Credentials == nil {
		t.Fatal("nil lists reach the UI")
	}
}

func newService(t *testing.T) *Service {
	t.Helper()
	s, err := NewService(filepath.Join(t.TempDir(), "hosts.json"))
	if err != nil {
		t.Fatal(err)
	}
	s.ping = func(context.Context, netip.Addr, time.Duration) (time.Duration, error) {
		return 0, errors.New("no answer")
	}
	return s
}
