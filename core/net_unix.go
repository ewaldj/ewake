//go:build !windows

package core

import (
	"bytes"
	"context"
	"crypto/rand"
	"net"
	"net/netip"
	"time"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
)

// ping uses unprivileged ICMP sockets, no admin rights needed.
func ping(ctx context.Context, ip netip.Addr, timeout time.Duration) (time.Duration, error) {
	var to net.Addr = &net.UDPAddr{IP: ip.AsSlice()}
	c, err := icmp.ListenPacket("udp4", "0.0.0.0")
	if err != nil { // Linux without net.ipv4.ping_group_range: raw socket, needs CAP_NET_RAW
		to = &net.IPAddr{IP: ip.AsSlice()}
		if c, err = icmp.ListenPacket("ip4:icmp", "0.0.0.0"); err != nil {
			return 0, err
		}
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()

	token := make([]byte, 24)
	rand.Read(token)
	msg := icmp.Message{Type: ipv4.ICMPTypeEcho, Body: &icmp.Echo{ID: int(token[0])<<8 | int(token[1]), Seq: 1, Data: token}}
	raw, err := msg.Marshal(nil)
	if err != nil {
		return 0, err
	}
	start := time.Now()
	c.SetDeadline(start.Add(timeout))
	if _, err := c.WriteTo(raw, to); err != nil {
		return 0, err
	}
	buf := make([]byte, 1500)
	for {
		n, _, err := c.ReadFrom(buf)
		if err != nil {
			return 0, err
		}
		m, err := icmp.ParseMessage(1, buf[:n])
		if err != nil || m.Type != ipv4.ICMPTypeEchoReply {
			continue
		}
		// The random value ties the reply to this request.
		if e, ok := m.Body.(*icmp.Echo); ok && bytes.Equal(e.Data, token) {
			return time.Since(start), nil
		}
	}
}
