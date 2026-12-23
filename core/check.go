package core

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxPorts     = 3
	checkTimeout = 1500 * time.Millisecond
)

var defaultPorts = []int{3389}

// cleanPorts: nil means default, an empty list means ICMP only.
func cleanPorts(in []int) ([]int, error) {
	if in == nil {
		return append([]int{}, defaultPorts...), nil
	}
	out, seen := []int{}, map[int]bool{}
	for _, p := range in {
		if p < 1 || p > 65535 {
			return nil, fmt.Errorf("Invalid TCP port %d", p)
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	if len(out) > maxPorts {
		return nil, fmt.Errorf("At most %d TCP ports per host", maxPorts)
	}
	return out, nil
}

func resolve(ctx context.Context, target string) (netip.Addr, error) {
	ip, err := netip.ParseAddr(target)
	if err != nil {
		rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		ips, err := net.DefaultResolver.LookupNetIP(rctx, "ip4", target)
		if err != nil || len(ips) == 0 {
			return ip, fmt.Errorf("DNS: %s not found", target)
		}
		ip = ips[0]
	}
	if ip = ip.Unmap(); !ip.Is4() {
		return ip, errors.New("Checking over IPv6 is not supported")
	}
	return ip, nil
}

// probe checks ICMP and all TCP ports in parallel. Online means: ping
// answered or at least one port open.
func (s *Service) probe(ctx context.Context, key, target string, ports []int) Status {
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	case <-ctx.Done():
		return Status{key, "offline", "Cancelled"}
	}
	ip, err := resolve(ctx, target)
	if err != nil {
		return Status{key, "error", err.Error()}
	}
	var wg sync.WaitGroup
	open := make([]bool, len(ports))
	for i, p := range ports {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d := net.Dialer{Timeout: checkTimeout}
			if c, err := d.DialContext(ctx, "tcp4", net.JoinHostPort(ip.String(), strconv.Itoa(p))); err == nil {
				open[i] = true
				c.Close()
			}
		}()
	}
	rtt, pingErr := s.ping(ctx, ip, checkTimeout)
	wg.Wait()

	var parts, tcp []string
	if pingErr == nil {
		ms := "<1 ms"
		if rtt >= time.Millisecond {
			ms = fmt.Sprintf("%d ms", rtt.Milliseconds())
		}
		parts = append(parts, "Ping "+ms)
	}
	for i, p := range ports {
		if open[i] {
			tcp = append(tcp, strconv.Itoa(p))
		}
	}
	if len(tcp) > 0 {
		parts = append(parts, "TCP "+strings.Join(tcp, ", "))
	}
	if len(parts) == 0 {
		return Status{key, "offline", "No answer"}
	}
	return Status{key, "online", "Online · " + strings.Join(parts, " · ")}
}
