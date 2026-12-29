package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

type Group struct {
	ID       string `json:"id"`
	ParentID string `json:"parentId"`
	Name     string `json:"name"`
}

type Host struct {
	ID          string   `json:"id"`
	GroupID     string   `json:"groupId"`
	Name        string   `json:"name"`
	MAC         string   `json:"mac"`
	Address     string   `json:"address"` // IP or FQDN; empty = name via DNS
	Description string   `json:"description"`
	Location    string   `json:"location"`
	Notes       string   `json:"notes"`
	Broadcasts  []string `json:"broadcasts"` // empty = broadcasts from the settings
	Ports       []int    `json:"ports"`      // TCP check, at most 3; empty = ICMP only

	OS           string `json:"os"` // windows | linux | empty = no shutdown
	CredentialID string `json:"credentialId"`
	Method       string `json:"method"`  // ssh | winrm (Windows only)
	SSHPort      int    `json:"sshPort"` // port of the chosen method
	HostKey      string `json:"hostKey"` // confirmed SSH fingerprint
}

type Settings struct {
	Broadcasts    []string `json:"broadcasts"`
	WakeTimeout   int      `json:"wakeTimeout"`   // seconds
	CheckInterval int      `json:"checkInterval"` // seconds, 0 = off
	Language      string   `json:"language"`      // en | de; texts are in frontend/lang.js
	// Both false = default: filter per column only
	SearchFilter    bool `json:"searchFilter"` // one field for all columns
	NoColumnFilters bool `json:"noColumnFilters"`
}

const dataVersion = 2

type data struct {
	Version     int          `json:"version"`
	Credentials []Credential `json:"credentials"`
	Groups      []Group      `json:"groups"`
	Hosts       []Host       `json:"hosts"`
	Settings    Settings     `json:"settings"`
}

func defaults() data {
	return data{Version: dataVersion, Credentials: []Credential{}, Groups: []Group{}, Hosts: []Host{}, Settings: Settings{
		Broadcasts: []string{limitedBroadcast.String()}, WakeTimeout: 180, CheckInterval: 5, Language: "en"}}
}

func DefaultPath() (string, error) {
	if p := os.Getenv("EWAKE_DATA"); p != "" {
		return p, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	// Folder name from the first release, kept so that existing data is found.
	return filepath.Join(dir, "WakeOnLAN", "hosts.json"), nil
}

// load reads the file. An unreadable file is set aside and never
// overwritten; warn explains this to the user.
func load(path string) (d data, warn string, err error) {
	d = defaults()
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return d, "", nil
	}
	if err != nil {
		return d, "", err
	}
	d.Version = 0
	if err := json.Unmarshal(b, &d); err != nil {
		bak := path + ".corrupt-" + time.Now().Format("20060102-150405")
		if e := os.Rename(path, bak); e != nil {
			return d, "", e
		}
		return defaults(), fmt.Sprintf("The host file was damaged and has been saved as %s", bak), nil
	}
	migrate(&d)
	return d, "", nil
}

// migrate brings data of older versions up to date.
func migrate(d *data) {
	if d.Version < 2 {
		if d.Settings.CheckInterval == 60 { // old default
			d.Settings.CheckInterval = 5
		}
		d.Version = dataVersion
	}
	for i := range d.Hosts {
		if d.Hosts[i].Ports == nil {
			d.Hosts[i].Ports = append([]int{}, defaultPorts...)
		}
		setMethod(&d.Hosts[i])
	}
}

func save(path string, d data) error { return WriteJSON(path, d) }

// WriteJSON replaces the file in one step and makes it readable for the owner only.
func WriteJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".hosts-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
