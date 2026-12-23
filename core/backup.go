package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"
)

const backupApp = "ewake"

// backup is the data file plus a header. It never contains passwords.
type backup struct {
	App     string `json:"app"`
	Created string `json:"created"`
	data
}

type BackupInfo struct {
	Created     string `json:"created"` // RFC 3339; empty = unknown
	Hosts       int    `json:"hosts"`
	Groups      int    `json:"groups"`
	Credentials int    `json:"credentials"`
}

func (s *Service) CreateBackup() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := json.MarshalIndent(backup{backupApp, time.Now().Format(time.RFC3339), s.d}, "", "  ")
	return string(b), err
}

// parseBackup accepts a backup or a plain hosts.json and checks everything the
// UI would check, because the file may have been edited.
func parseBackup(text string) (backup, error) {
	b := backup{data: defaults()}
	bad := errors.New("This file is not an ewake backup")
	var head map[string]json.RawMessage
	if json.Unmarshal([]byte(text), &head) != nil || head["hosts"] == nil || head["settings"] == nil {
		return b, bad
	}
	b.Version = 0
	if json.Unmarshal([]byte(text), &b) != nil || b.App != "" && b.App != backupApp {
		return b, bad
	}
	if b.Version > dataVersion {
		return b, errors.New("This backup was created by a newer version of ewake")
	}
	d := &b.data
	migrate(d)
	// null in the file must not reach the UI
	d.Credentials, d.Groups, d.Hosts = append([]Credential{}, d.Credentials...), append([]Group{}, d.Groups...), append([]Host{}, d.Hosts...)

	if err := cleanSettings(&d.Settings); err != nil {
		return b, fmt.Errorf("The backup is damaged: %w", err)
	}
	ids, macs := map[string]bool{}, map[string]bool{}
	unique := func(id string) bool {
		ok := id != "" && !ids[id]
		ids[id] = true
		return ok
	}
	for _, c := range d.Credentials {
		if !unique(c.ID) || c.Username == "" {
			return b, fmt.Errorf("The backup is damaged: %w", errors.New("Credentials not found"))
		}
	}
	for _, g := range d.Groups {
		if !unique(g.ID) || !groupExists(d, g.ParentID) {
			return b, fmt.Errorf("The backup is damaged: %w", errors.New("Group not found"))
		}
	}
	if len(subtree(d, "")) != len(d.Groups)+1 { // a cycle is not reachable from the top level
		return b, fmt.Errorf("The backup is damaged: %w", errors.New("A group cannot be moved into itself"))
	}
	for i := range d.Hosts {
		h := &d.Hosts[i]
		err := cleanHost(h)
		if err == nil {
			err = cleanRemote(d, h)
		}
		if err == nil && !groupExists(d, h.GroupID) {
			err = errors.New("Group not found")
		}
		if err == nil && (!unique(h.ID) || macs[h.MAC]) {
			err = fmt.Errorf("This MAC address already belongs to “%s”", h.Name)
		}
		if err != nil {
			return b, fmt.Errorf("The backup is damaged: %w", err)
		}
		macs[h.MAC] = true
	}
	return b, nil
}

// CheckBackup shows what a restore would bring in, without changing anything.
func (s *Service) CheckBackup(text string) (BackupInfo, error) {
	b, err := parseBackup(text)
	return BackupInfo{b.Created, len(b.Hosts), len(b.Groups), len(b.Credentials)}, err
}

// RestoreBackup replaces the whole configuration. The previous file is kept
// next to it; the result is its path (empty = there was none).
func (s *Service) RestoreBackup(text string) (string, error) {
	b, err := parseBackup(text)
	if err != nil {
		return "", err
	}
	var old []string
	kept := ""
	err = s.change(func(d *data) error {
		cur, err := os.ReadFile(s.path)
		if err == nil {
			kept = s.path + ".before-restore-" + time.Now().Format("20060102-150405.000")
			err = os.WriteFile(kept, cur, 0o600)
		} else if errors.Is(err, os.ErrNotExist) {
			err = nil
		}
		if err != nil {
			return fmt.Errorf("Saving failed: %w", err)
		}
		for _, h := range slices.Concat(d.Hosts, b.Hosts) {
			old = append(old, h.ID)
		}
		*d = b.data
		return nil
	})
	if err != nil {
		return "", err
	}
	s.forget(old)
	go s.checkAndWait(nil)
	return kept, nil
}

// WriteBackupFile writes the current configuration to path.
func (s *Service) WriteBackupFile(path string) error {
	t, err := s.CreateBackup()
	if err == nil {
		err = os.WriteFile(path, []byte(t), 0o600)
	}
	return err
}
