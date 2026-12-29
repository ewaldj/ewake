package core

import (
	"encoding/binary"
	"syscall"
)

const ipUnicastIf = 50 // IP_UNICAST_IF, missing in package syscall

// bindInterface selects the interface for 255.255.255.255. Unlike
// SO_BINDTODEVICE this needs no special rights.
func bindInterface(index int) func(string, string, syscall.RawConn) error {
	return func(_, _ string, rc syscall.RawConn) error {
		var err error
		if e := rc.Control(func(fd uintptr) {
			i := uint32(index) // expected in network byte order
			err = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IP, ipUnicastIf, int(int32(htonl(i))))
		}); e != nil {
			return e
		}
		return err
	}
}

func htonl(v uint32) uint32 {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], v)
	return binary.NativeEndian.Uint32(b[:])
}
