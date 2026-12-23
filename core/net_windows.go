package core

import (
	"context"
	"encoding/binary"
	"fmt"
	"net/netip"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// On Windows the local bind address already selects the interface.
func bindInterface(int) func(string, string, syscall.RawConn) error { return nil }

var (
	iphlpapi            = windows.NewLazySystemDLL("iphlpapi.dll")
	procIcmpCreateFile  = iphlpapi.NewProc("IcmpCreateFile")
	procIcmpSendEcho    = iphlpapi.NewProc("IcmpSendEcho")
	procIcmpCloseHandle = iphlpapi.NewProc("IcmpCloseHandle")
)

// ping uses the Windows ICMP API, no admin rights needed.
func ping(ctx context.Context, ip netip.Addr, timeout time.Duration) (time.Duration, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	h, _, err := procIcmpCreateFile.Call()
	if windows.Handle(h) == windows.InvalidHandle {
		return 0, err
	}
	defer procIcmpCloseHandle.Call(h)
	a := ip.As4()
	data := []byte("wake-on-lan-check")
	reply := make([]byte, 512)
	n, _, err := procIcmpSendEcho.Call(h,
		uintptr(binary.LittleEndian.Uint32(a[:])),
		uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), 0,
		uintptr(unsafe.Pointer(&reply[0])), uintptr(len(reply)),
		uintptr(timeout.Milliseconds()))
	if n == 0 {
		return 0, err
	}
	// ICMP_ECHO_REPLY: Address, Status, RoundTripTime (32 bit each)
	if st := binary.LittleEndian.Uint32(reply[4:]); st != 0 {
		return 0, fmt.Errorf("ICMP status %d", st)
	}
	return time.Duration(binary.LittleEndian.Uint32(reply[8:])) * time.Millisecond, nil
}
