package main

import (
	"errors"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
	"time"
)

const (
	program     = "/usr/local/bin/ewake-server"
	dataDir     = "/Library/Application Support/ewake-server"
	serviceUser = "_ewake"
	label       = "cc.jeitler.ewake-server"
	plistFile   = "/Library/LaunchDaemons/" + label + ".plist"
	logHint     = dataDir + "/ewake-server.log"
)

const plist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>` + label + `</string>
<key>ProgramArguments</key><array>
<string>` + program + `</string><string>run</string>
<string>-data</string><string>` + dataDir + `</string>
<string>-log</string><string>` + logHint + `</string>
</array>
<key>UserName</key><string>` + serviceUser + `</string>
<key>RunAtLoad</key><true/>
<key>KeepAlive</key><true/>
</dict></plist>
`

// createUser creates a hidden system user with the first free ID from 300.
func createUser() error {
	if _, err := user.Lookup(serviceUser); err == nil {
		return nil
	}
	used := map[string]bool{}
	for _, l := range [][]string{{"/Users", "UniqueID"}, {"/Groups", "PrimaryGroupID"}} {
		out, err := exec.Command("dscl", ".", "-list", l[0], l[1]).Output()
		if err != nil {
			return err
		}
		for line := range strings.Lines(string(out)) {
			if f := strings.Fields(line); len(f) > 1 {
				used[f[len(f)-1]] = true
			}
		}
	}
	id := ""
	for i := 300; i < 500 && id == ""; i++ {
		if s := strconv.Itoa(i); !used[s] {
			id = s
		}
	}
	if id == "" {
		return errors.New("no free user ID between 300 and 499")
	}
	g, u := "/Groups/"+serviceUser, "/Users/"+serviceUser
	for _, a := range [][]string{
		{g}, {g, "PrimaryGroupID", id}, {g, "Password", "*"},
		{u}, {u, "UniqueID", id}, {u, "PrimaryGroupID", id}, {u, "UserShell", "/usr/bin/false"},
		{u, "NFSHomeDirectory", "/var/empty"}, {u, "RealName", "ewake-server"}, {u, "Password", "*"}, {u, "IsHidden", "1"},
	} {
		if err := sh("dscl", append([]string{".", "-create"}, a...)...); err != nil {
			return err
		}
	}
	return nil
}

func loaded() bool { return exec.Command("launchctl", "print", "system/"+label).Run() == nil }

func stopService() error {
	if !loaded() {
		return nil
	}
	if err := sh("launchctl", "bootout", "system/"+label); err != nil && loaded() {
		return err
	}
	for range 50 { // bootout returns before the program has ended
		if !loaded() {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return errors.New("the service does not stop")
}

func startService(string) error {
	if err := os.WriteFile(plistFile, []byte(plist), 0o644); err != nil {
		return err
	}
	if err := sh("launchctl", "enable", "system/"+label); err != nil {
		return err
	}
	return sh("launchctl", "bootstrap", "system", plistFile)
}

func removeService() error {
	if err := stopService(); err != nil {
		return err
	}
	for _, p := range []string{plistFile, program} {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}
