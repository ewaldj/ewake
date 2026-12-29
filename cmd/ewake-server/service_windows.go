package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const (
	serviceName = "ewake-server"
	needAdmin   = "please run this command in a terminal opened as administrator"
)

var (
	program = filepath.Join(folder(windows.FOLDERID_ProgramFiles, `C:\Program Files`), "ewake-server", "ewake-server.exe")
	dataDir = filepath.Join(folder(windows.FOLDERID_ProgramData, `C:\ProgramData`), "ewake-server")
	logHint = filepath.Join(dataDir, "ewake-server.log")
)

func folder(id *windows.KNOWNFOLDERID, otherwise string) string {
	if p, err := windows.KnownFolderPath(id, 0); err == nil {
		return p
	}
	return otherwise
}

func isAdmin() bool { return windows.GetCurrentProcessToken().IsElevated() }

func sameOwner(string, string) error { return nil } // permissions are inherited from the folder

// prepareData allows only SYSTEM, administrators and the service account
// (LocalService). Normal users could otherwise read ProgramData.
func prepareData() error {
	if fi, err := os.Lstat(dataDir); err == nil {
		if !fi.IsDir() {
			return errors.New("is not a folder")
		}
		sd, err := windows.GetNamedSecurityInfo(dataDir, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
		if err != nil {
			return err
		}
		o, _, err := sd.Owner()
		if err != nil {
			return err
		}
		if !o.IsWellKnown(windows.WinBuiltinAdministratorsSid) && !o.IsWellKnown(windows.WinLocalSystemSid) {
			return errors.New("the folder already exists and belongs to a normal user, please check and remove it")
		}
	} else if err := os.Mkdir(dataDir, 0o700); err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString("O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;LS)")
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	acl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(dataDir, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, owner, nil, acl, nil)
}

// withService calls f with the service, or does nothing if there is none.
func withService(f func(*mgr.Service) error) error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(serviceName)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return nil
	}
	if err != nil {
		return err
	}
	defer s.Close()
	return f(s)
}

func stopService() error {
	return withService(func(s *mgr.Service) error {
		if _, err := s.Control(svc.Stop); err != nil && !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) {
			return err
		}
		for range 50 {
			st, err := s.Query()
			if err != nil {
				return err
			}
			if st.State == svc.Stopped {
				time.Sleep(300 * time.Millisecond) // until the program file is free
				return nil
			}
			time.Sleep(200 * time.Millisecond)
		}
		return errors.New("the service does not stop")
	})
}

func startService(port string) error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(serviceName)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		s, err = m.CreateService(serviceName, program, mgr.Config{
			StartType: mgr.StartAutomatic, ServiceStartName: `NT AUTHORITY\LocalService`,
			DisplayName: "ewake-server", Description: "Wake on LAN with a web UI",
		}, "run", "-data", dataDir, "-log", logHint)
	}
	if err != nil {
		return err
	}
	defer s.Close()
	again := mgr.RecoveryAction{Type: mgr.ServiceRestart, Delay: 5 * time.Second}
	if err := s.SetRecoveryActions([]mgr.RecoveryAction{again, again, again}, 24*3600); err != nil {
		return err
	}
	if err := s.SetRecoveryActionsOnNonCrashFailures(true); err != nil {
		return err
	}
	firewall("delete", "rule", "name="+serviceName)
	if err := firewall("add", "rule", "name="+serviceName, "dir=in", "action=allow", "protocol=TCP", "localport="+port,
		"program="+program, "profile=private,domain"); err != nil {
		fmt.Println("The firewall rule could not be created:", err)
	} else {
		fmt.Printf("Firewall: TCP %s is open in private and domain networks.\n", port)
	}
	return s.Start()
}

func firewall(args ...string) error {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	return exec.Command(filepath.Join(dir, "netsh.exe"), append([]string{"advfirewall", "firewall"}, args...)...).Run()
}

func removeService() error {
	if err := stopService(); err != nil {
		return err
	}
	if err := withService(func(s *mgr.Service) error { return s.Delete() }); err != nil {
		return err
	}
	firewall("delete", "rule", "name="+serviceName)
	if err := os.Remove(program); err != nil && !os.IsNotExist(err) {
		fmt.Println("Please delete the program yourself:", program)
	}
	return nil
}

type handler struct{ run func(context.Context) error }

func (h handler) Execute(_ []string, req <-chan svc.ChangeRequest, st chan<- svc.Status) (bool, uint32) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- h.run(ctx) }()
	const accepts = svc.AcceptStop | svc.AcceptShutdown
	st <- svc.Status{State: svc.Running, Accepts: accepts}
	for {
		select {
		case err := <-done:
			if err != nil {
				log.Print("Error: ", err)
				return true, 1
			}
			return false, 0
		case r := <-req:
			switch r.Cmd {
			case svc.Interrogate:
				st <- r.CurrentStatus
			case svc.Stop, svc.Shutdown:
				st <- svc.Status{State: svc.StopPending, WaitHint: 5000}
				cancel()
				<-done
				return false, 0
			}
		}
	}
}

func runService(run func(context.Context) error) error {
	if ok, err := svc.IsWindowsService(); err != nil {
		return err
	} else if ok {
		return svc.Run(serviceName, handler{run})
	}
	return runForeground(run)
}
