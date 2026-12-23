package core

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

const defaultPort = 9

var limitedBroadcast = netip.MustParseAddr("255.255.255.255")

func magicPacket(mac string) ([]byte, error) {
	m, err := hex.DecodeString(strings.ReplaceAll(mac, ":", ""))
	if err != nil || len(m) != 6 {
		return nil, fmt.Errorf("Invalid MAC address %q", mac)
	}
	p := make([]byte, 0, 102)
	for i := 0; i < 6; i++ {
		p = append(p, 0xff)
	}
	for i := 0; i < 16; i++ {
		p = append(p, m...)
	}
	return p, nil
}

// ParseBroadcast accepts "192.168.1.255", "192.168.1.255:7" and
// "192.168.1.0/24" (broadcast is calculated), each with "# comment".
func ParseBroadcast(s string) (netip.AddrPort, error) {
	s, _, _ = strings.Cut(s, "#")
	s = strings.TrimSpace(s)
	bad := fmt.Errorf("Invalid broadcast address %q", s)
	host, port := s, defaultPort
	if h, p, ok := strings.Cut(s, ":"); ok {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return netip.AddrPort{}, bad
		}
		host, port = h, n
	}
	var addr netip.Addr
	if strings.Contains(host, "/") {
		p, err := netip.ParsePrefix(host)
		if err != nil || !p.Addr().Is4() {
			return netip.AddrPort{}, bad
		}
		addr = broadcastOf(p)
	} else {
		a, err := netip.ParseAddr(host)
		if err != nil || !a.Is4() || a.IsUnspecified() {
			return netip.AddrPort{}, bad
		}
		addr = a
	}
	return netip.AddrPortFrom(addr, uint16(port)), nil
}

func broadcastOf(p netip.Prefix) netip.Addr {
	b := p.Addr().As4()
	for i := p.Bits(); i < 32; i++ {
		b[i/8] |= 1 << (7 - i%8)
	}
	return netip.AddrFrom4(b)
}

// cleanBroadcasts checks a list and removes empty lines and duplicates.
func cleanBroadcasts(in []string) ([]string, error) {
	out, seen := []string{}, map[netip.AddrPort]bool{}
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		ap, err := ParseBroadcast(s)
		if err != nil {
			return nil, err
		}
		if !seen[ap] {
			seen[ap] = true
			out = append(out, s)
		}
	}
	return out, nil
}

type localNet struct {
	index int
	name  string
	pfx   netip.Prefix
}

func localNets() []localNet {
	var out []localNet
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagBroadcast == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			p, err := netip.ParsePrefix(a.String())
			if err == nil && p.Addr().Is4() && p.Bits() < 31 {
				out = append(out, localNet{i.Index, i.Name, p})
			}
		}
	}
	return out
}

type sender struct {
	conns map[netip.Addr][]net.PacketConn
}

func (s *sender) close() {
	for _, cs := range s.conns {
		for _, c := range cs {
			c.Close()
		}
	}
}

// open: the system would send 255.255.255.255 via a single interface only,
// so each active interface gets its own socket.
func (s *sender) open(a netip.Addr) ([]net.PacketConn, error) {
	if cs, ok := s.conns[a]; ok {
		return cs, nil
	}
	var cs []net.PacketConn
	var last error
	if a == limitedBroadcast {
		for _, n := range localNets() {
			lc := net.ListenConfig{Control: bindInterface(n.index)}
			c, err := lc.ListenPacket(context.Background(), "udp4", net.JoinHostPort(n.pfx.Addr().String(), "0"))
			if err != nil {
				last = err
				continue
			}
			cs = append(cs, c)
		}
		if len(cs) == 0 && last == nil {
			last = errors.New("no active network connection")
		}
	} else if c, err := net.ListenPacket("udp4", ":0"); err != nil {
		last = err
	} else {
		cs = append(cs, c)
	}
	if len(cs) == 0 {
		return nil, last
	}
	s.conns[a] = cs
	return cs, nil
}

func (s *sender) send(mac string, broadcasts []string) error {
	pkt, err := magicPacket(mac)
	if err != nil {
		return err
	}
	var errs []error
	for _, b := range broadcasts {
		ap, err := ParseBroadcast(b)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		cs, err := s.open(ap.Addr())
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", ap, err))
			continue
		}
		sent := false
		var last error
		for _, c := range cs {
			if _, err := c.WriteTo(pkt, net.UDPAddrFromAddrPort(ap)); err != nil {
				last = err
			} else {
				sent = true
			}
		}
		if !sent {
			errs = append(errs, fmt.Errorf("%s: %w", ap, last))
		}
	}
	return errors.Join(errs...)
}

type wakeJob struct {
	key, mac, target string
	broadcasts       []string
	ports            []int
}

// sendAll sends every packet three times (UDP is lossy) and reports
// errors of the first round per key.
func sendAll(jobs []wakeJob) map[string]error {
	s := &sender{conns: map[netip.Addr][]net.PacketConn{}}
	defer s.close()
	errs := map[string]error{}
	for round := 0; round < 3; round++ {
		if round > 0 {
			time.Sleep(100 * time.Millisecond)
		}
		for _, j := range jobs {
			if err := s.send(j.mac, j.broadcasts); err != nil && round == 0 {
				errs[j.key] = err
			}
			time.Sleep(time.Millisecond)
		}
	}
	return errs
}
