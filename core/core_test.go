package core

import (
	"bytes"
	"context"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseLine(t *testing.T) {
	const m = "00:11:22:AA:BB:CC"
	for _, c := range []struct{ in, mac, addr, name, desc string }{
		{"00:11:22:aa:bb:cc", m, "", "", ""},
		{"00-11-22-AA-BB-CC", m, "", "", ""},
		{"0011.22aa.bbcc", m, "", "", ""},
		{"00.11.22.aa.bb.cc", m, "", "", ""},
		{"001122aabbcc", m, "", "", ""},
		{"001122-aabbcc", m, "", "", ""},
		{"0x001122aabbcc", m, "", "", ""},
		{"00 11 22 aa bb cc", m, "", "", ""},
		{"0011 22aa bbcc", m, "", "", ""},
		{"0:11:22:aa:bb:cc", m, "", "", ""},
		{"\ufeff001122AABBCC", m, "", "", ""},
		{"001122aabbcc 192.168.1.10", m, "192.168.1.10", "", ""},
		{"192.168.1.10 0011.22aa.bbcc", m, "192.168.1.10", "", ""},
		{"001122aabbcc pc1.example.com", m, "pc1.example.com", "", ""},
		{"00:11:22:aa:bb:cc;10.0.0.5;PC Meier;Büro 3", m, "10.0.0.5", "PC Meier", "Büro 3"},
		{"PC1\t00-11-22-aa-bb-cc\t10.0.0.5/24", m, "10.0.0.5", "PC1", ""},
		{"001122aabbcc pc1 Büro Meier # Etage 2", m, "", "pc1", "Büro Meier, Etage 2"},
		{"001122aabbcc 10.0.0.5 pc1.example.com", m, "10.0.0.5", "pc1.example.com", ""},
		{"MAC: 001122aabbcc IP: 10.0.0.5", m, "10.0.0.5", "", ""},
		{"mac=00:11:22:aa:bb:cc, host=srv.local", m, "srv.local", "", ""},
		{"001122aabbcc: pc1", m, "", "pc1", ""},
		{"2001:db8:0:1:2:3:4:5 001122aabbcc", m, "2001:db8:0:1:2:3:4:5", "", ""},
		{"srv-00-11-22-33-44-55.local 001122aabbcc", m, "srv-00-11-22-33-44-55.local", "", ""},
		{`"001122aabbcc","10.0.0.5","pc1"`, m, "10.0.0.5", "pc1", ""},
		{"? (192.168.1.1) at 0:11:22:aa:bb:cc on en0", m, "192.168.1.1", "?", "at on en0"},
	} {
		e, ok := ParseLine(c.in)
		if !ok || e.Error != "" || e.MAC != c.mac || e.Address != c.addr || e.Name != c.name || e.Description != c.desc {
			t.Errorf("%q => %+v", c.in, e)
		}
	}
	for _, in := range []string{"hello", "00:11:22:33:44", "2001:db8:0:1:2:3:4:5", "0011223344556", "10.0.0.5",
		"000000000000", "ff:ff:ff:ff:ff:ff", "001122aabbcc 001122aabbcd", "00:11:22:33:44:gg"} {
		if e, _ := ParseLine(in); e.Error == "" {
			t.Errorf("%q should be an error: %+v", in, e)
		}
	}
	if n := len(ParseText("# x\r\n\r\n001122aabbcc\r\n// y\nrubbish")); n != 2 {
		t.Errorf("lines: %d", n)
	}
}

func TestBroadcast(t *testing.T) {
	for in, want := range map[string]string{"192.168.1.255": "192.168.1.255:9", "10.0.0.255:7 # Büro": "10.0.0.255:7",
		"10.1.0.0/22": "10.1.3.255:9", "255.255.255.255": "255.255.255.255:9"} {
		if got, err := ParseBroadcast(in); err != nil || got.String() != want {
			t.Errorf("%s => %v %v", in, got, err)
		}
	}
	for _, in := range []string{"", "abc", "300.1.1.1", "10.0.0.1:0", "10.0.0.1:99999", "::1", "10.0.0.0/33"} {
		if _, err := ParseBroadcast(in); err == nil {
			t.Errorf("%q should be invalid", in)
		}
	}
}

func svc(t *testing.T) *Service {
	s, err := NewService(filepath.Join(t.TempDir(), "x", "hosts.json"))
	if err != nil {
		t.Fatal(err)
	}
	s.retry = 50 * time.Millisecond
	s.secrets = &MemorySecrets{}
	return s
}

func waitState(t *testing.T, s *Service, key, want string) Status {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if st := s.GetState().Status[key]; st.State == want {
			return st
		}
	}
	t.Fatalf("%s: %+v instead of %s", key, s.GetState().Status[key], want)
	return Status{}
}

// The packet reaches several targets and the host turns green afterwards.
func TestWakeAndCheck(t *testing.T) {
	var bc []string
	var ls []net.PacketConn
	for i := 0; i < 2; i++ {
		l, err := net.ListenPacket("udp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		ls, bc = append(ls, l), append(bc, l.LocalAddr().String())
	}
	s := svc(t)
	var up atomic.Bool
	s.ping = func(ctx context.Context, ip netip.Addr, d time.Duration) (time.Duration, error) {
		if !up.Load() {
			return 0, os.ErrDeadlineExceeded
		}
		return ping(ctx, ip, d) // real ping
	}
	if err := s.SaveSettings(Settings{Broadcasts: bc, WakeTimeout: 10}); err != nil {
		t.Fatal(err)
	}
	h, err := s.SaveHost(Host{Name: "a", MAC: "0011.22aa.bbcc 127.0.0.1"})
	if err != nil || h.Address != "127.0.0.1" {
		t.Fatal(h, err)
	}
	if s.WakeHosts([]string{h.ID}) != 1 {
		t.Fatal("not woken")
	}
	want := append(bytes.Repeat([]byte{0xff}, 6), bytes.Repeat([]byte{0, 0x11, 0x22, 0xaa, 0xbb, 0xcc}, 16)...)
	for _, l := range ls {
		buf := make([]byte, 200)
		l.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, _, err := l.ReadFrom(buf)
		if err != nil || !bytes.Equal(buf[:n], want) {
			t.Fatalf("wrong packet: %x %v", buf[:n], err)
		}
	}
	up.Store(true)
	waitState(t, s, h.ID, "online")
	if s.WakeList("001122334455 localhost\n001122334456") != 2 {
		t.Fatal("list")
	}
	waitState(t, s, "list:00:11:22:33:44:55", "online")
	waitState(t, s, "list:00:11:22:33:44:56", "sent")
}

func TestPingUnreachable(t *testing.T) {
	if _, err := ping(context.Background(), netip.MustParseAddr("192.0.2.1"), 300*time.Millisecond); err == nil {
		t.Fatal("192.0.2.1 must not answer")
	}
}

func TestTreeImportPersist(t *testing.T) {
	s := svc(t)
	a, _ := s.SaveGroup(Group{Name: "Vienna"})
	b, _ := s.SaveGroup(Group{Name: "Floor 1", ParentID: a.ID})
	a.ParentID = b.ID
	if _, err := s.SaveGroup(a); err == nil {
		t.Fatal("cycle allowed")
	}
	list := "001122334455 127.0.0.1 pc1\nrubbish\n0011.2233.4456;127.0.0.1;pc2\n001122334455 duplicate"
	r, err := s.ImportList(list, b.ID, "Neu", false)
	if err != nil || r != (ImportResult{2, 0, 1, 1}) {
		t.Fatal(r, err)
	}
	r, _ = s.ImportList("001122334455 127.0.0.1 renamed", "", "", true)
	if r.Updated != 1 {
		t.Fatal(r)
	}
	if _, err := s.SaveHost(Host{MAC: "00-11-22-33-44-55"}); err == nil {
		t.Fatal("duplicate MAC allowed")
	}
	s2, err := NewService(s.path)
	if err != nil || len(s2.d.Hosts) != 2 || len(s2.d.Groups) != 3 || s2.d.Hosts[0].Name != "renamed" {
		t.Fatal(s2.d, err)
	}
	if err := s2.DeleteGroup(a.ID); err != nil || len(s2.d.Hosts)+len(s2.d.Groups) != 0 {
		t.Fatal(s2.d, err)
	}
}

func TestCorruptFileKept(t *testing.T) {
	p := filepath.Join(t.TempDir(), "hosts.json")
	os.WriteFile(p, []byte("{broken"), 0o600)
	s, err := NewService(p)
	if err != nil || s.warning == "" {
		t.Fatal(err)
	}
	if m, _ := filepath.Glob(p + ".corrupt-*"); len(m) != 1 {
		t.Fatal("no backup")
	}
}

func TestDecodeText(t *testing.T) {
	for _, b := range [][]byte{[]byte("Bü"), {'B', 0xfc}, {0xff, 0xfe, 'B', 0, 0xfc, 0}, {0xfe, 0xff, 0, 'B', 0, 0xfc}} {
		if got := decodeText(b); got != "Bü" {
			t.Errorf("%x => %q", b, got)
		}
	}
}
