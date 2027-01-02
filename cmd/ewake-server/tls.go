package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// certs loads the certificate and loads it again when the files change, so a
// renewed one (e.g. Let's Encrypt) needs no restart. The same applies when
// server.json names other files.
type certs struct {
	dir       string
	cfg       *configFile
	mu        sync.Mutex
	cert, key string
	self      bool
	cur       *tls.Certificate
	stamp     [2]time.Time
}

func newCerts(dir string, cfg *configFile) (*certs, error) {
	if c, _ := cfg.get(); (c.Cert == "") != (c.Key == "") {
		return nil, errors.New("server.json: cert and key must be set together")
	}
	s := &certs{dir: dir, cfg: cfg}
	_, err := s.get(nil)
	return s, err
}

func (s *certs) choose() {
	c, _ := s.cfg.get() // the last valid configuration in case of an error
	self := c.Cert == "" && c.Key == ""
	if self {
		c.Cert, c.Key = filepath.Join(s.dir, "self-signed.crt"), filepath.Join(s.dir, "self-signed.key")
	}
	if c.Cert != s.cert || c.Key != s.key {
		s.cert, s.key, s.self, s.stamp = c.Cert, c.Key, self, [2]time.Time{}
	}
}

func (s *certs) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.choose()
	var now [2]time.Time
	for i, p := range []string{s.cert, s.key} {
		if fi, err := os.Stat(p); err == nil {
			now[i] = fi.ModTime()
		}
	}
	if s.cur == nil || now != s.stamp {
		c, err := tls.LoadX509KeyPair(s.cert, s.key)
		if s.self && errors.Is(err, os.ErrNotExist) {
			return s.create()
		}
		s.stamp = now
		if err == nil {
			s.cur = &c
		} else if err = fmt.Errorf("certificate: %w", err); s.cur == nil {
			return nil, err
		} else {
			log.Print(err, " (the previous one stays in use)")
		}
	}
	if s.self && time.Until(s.cur.Leaf.NotAfter) < 30*24*time.Hour {
		return s.create()
	}
	return s.cur, nil
}

func (s *certs) create() (*tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		return nil, err
	}
	t := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: "ewake-server", Organization: []string{"self-signed"}},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(0, 0, 800), // Apple accepts at most 825 days
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true, DNSNames: []string{"localhost"},
	}
	if h, _ := os.Hostname(); h != "" {
		short, _, _ := strings.Cut(h, ".")
		t.DNSNames = append(t.DNSNames, short, short+".local")
		if h != short && h != short+".local" {
			t.DNSNames = append(t.DNSNames, h)
		}
	}
	t.IPAddresses = append([]net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback}, localIPs()...)
	der, err := x509.CreateCertificate(rand.Reader, t, t, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	kb, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	cp, kp := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kb})
	os.Remove(s.key) // so that the mode below applies
	os.Remove(s.cert)
	if err := errors.Join(os.WriteFile(s.key, kp, 0o600), os.WriteFile(s.cert, cp, 0o644)); err != nil {
		return nil, err
	}
	c, err := tls.X509KeyPair(cp, kp)
	if err != nil {
		return nil, err
	}
	s.cur, s.stamp = &c, [2]time.Time{} // read once more with the next connection
	return s.cur, nil
}

func (s *certs) fingerprint() string {
	c, err := s.get(nil)
	if err != nil {
		return ""
	}
	h := sha256.Sum256(c.Certificate[0])
	return strings.ReplaceAll(fmt.Sprintf("% X", h[:]), " ", ":")
}

func localIPs() (out []net.IP) {
	as, _ := net.InterfaceAddrs()
	for _, a := range as {
		if n, ok := a.(*net.IPNet); ok && n.IP.IsGlobalUnicast() {
			out = append(out, n.IP)
		}
	}
	return out
}
