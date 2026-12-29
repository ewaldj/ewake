//go:build !windows

package main

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const needAdmin = "please run this command with sudo"

func isAdmin() bool { return os.Geteuid() == 0 }

func runService(run func(context.Context) error) error { return runForeground(run) }

func sh(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %w %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// prepareData gives the data folder to the service user.
func prepareData() error {
	if err := createUser(); err != nil {
		return err
	}
	u, err := user.Lookup(serviceUser)
	if err != nil {
		return err
	}
	uid, err1 := strconv.Atoi(u.Uid)
	gid, err2 := strconv.Atoi(u.Gid)
	if err1 != nil || err2 != nil {
		return fmt.Errorf("user %s: invalid ID", serviceUser)
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dataDir, 0o700); err != nil {
		return err
	}
	return filepath.WalkDir(dataDir, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Lchown(p, uid, gid)
	})
}

// sameOwner lets the service read a file that root has written.
func sameOwner(dir, file string) error {
	fi, err := os.Stat(dir)
	if err != nil || !isAdmin() {
		return err
	}
	st := fi.Sys().(*syscall.Stat_t)
	return os.Lchown(file, int(st.Uid), int(st.Gid))
}
