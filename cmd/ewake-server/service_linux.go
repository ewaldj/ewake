package main

import (
	"os"
	"os/user"
)

const (
	program     = "/usr/local/bin/ewake-server"
	dataDir     = "/var/lib/ewake-server"
	serviceUser = "ewake"
	unitFile    = "/etc/systemd/system/ewake-server.service"
	logHint     = "journalctl -u ewake-server"
)

// CAP_NET_RAW: ping on systems without net.ipv4.ping_group_range.
// CAP_NET_BIND_SERVICE: ports below 1024, e.g. 443.
const unit = `[Unit]
Description=ewake Wake on LAN server
After=network-online.target
Wants=network-online.target

[Service]
User=` + serviceUser + `
ExecStart=` + program + ` run -data ` + dataDir + `
Restart=on-failure
RestartSec=5
AmbientCapabilities=CAP_NET_RAW CAP_NET_BIND_SERVICE
CapabilityBoundingSet=CAP_NET_RAW CAP_NET_BIND_SERVICE
NoNewPrivileges=yes
ProtectSystem=strict
ReadWritePaths=` + dataDir + `
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectControlGroups=yes
RestrictAddressFamilies=AF_INET AF_INET6 AF_NETLINK AF_UNIX

[Install]
WantedBy=multi-user.target
`

func createUser() error {
	if _, err := user.Lookup(serviceUser); err == nil {
		return nil
	}
	return sh("useradd", "--system", "--user-group", "--no-create-home", "--home-dir", dataDir, "--shell", "/usr/sbin/nologin", serviceUser)
}

func stopService() error {
	if _, err := os.Stat(unitFile); err != nil {
		return nil
	}
	return sh("systemctl", "stop", "ewake-server")
}

func startService(string) error {
	if err := os.WriteFile(unitFile, []byte(unit), 0o644); err != nil {
		return err
	}
	if err := sh("systemctl", "daemon-reload"); err != nil {
		return err
	}
	return sh("systemctl", "enable", "--now", "ewake-server")
}

func removeService() error {
	if _, err := os.Stat(unitFile); err == nil {
		if err := sh("systemctl", "disable", "--now", "ewake-server"); err != nil {
			return err
		}
		if err := os.Remove(unitFile); err != nil {
			return err
		}
		if err := sh("systemctl", "daemon-reload"); err != nil {
			return err
		}
	}
	if err := os.Remove(program); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
