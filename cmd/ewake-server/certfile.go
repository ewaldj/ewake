package main

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"software.sslmate.com/src/go-pkcs12"
)

// The uploaded certificate, its chain and the key are in one file, so they are
// always replaced together.
const uploadedCert = "certificate.pem"

// readCertificate accepts one PKCS #12 file, or certificate, chain and key in
// any number of PEM files. It returns the chain, server certificate first.
func readCertificate(files [][]byte, password string) ([]*x509.Certificate, crypto.Signer, error) {
	var cs []*x509.Certificate
	var key any
	for _, b := range files {
		if !bytes.Contains(b, []byte("-----BEGIN ")) {
			if c, err := x509.ParseCertificate(b); err == nil {
				cs = append(cs, c)
				continue
			}
			k, c, more, err := pkcs12.DecodeChain(b, password)
			if errors.Is(err, pkcs12.ErrIncorrectPassword) {
				return nil, nil, errors.New("Wrong password for the certificate file")
			}
			if err != nil {
				return nil, nil, errors.New("This is not a certificate in PEM or PFX format")
			}
			key, cs = k, append(append(cs, c), more...)
			continue
		}
		for p, rest := pem.Decode(b); p != nil; p, rest = pem.Decode(rest) {
			var err error
			switch {
			case p.Type == "CERTIFICATE":
				var c *x509.Certificate
				if c, err = x509.ParseCertificate(p.Bytes); err == nil {
					cs = append(cs, c)
				}
			case p.Type == "ENCRYPTED PRIVATE KEY" || strings.Contains(p.Headers["Proc-Type"], "ENCRYPTED"):
				return nil, nil, errors.New("The private key is protected by a password. Please use a PFX file or a key without password")
			case p.Type == "PRIVATE KEY":
				key, err = x509.ParsePKCS8PrivateKey(p.Bytes)
			case p.Type == "RSA PRIVATE KEY":
				key, err = x509.ParsePKCS1PrivateKey(p.Bytes)
			case p.Type == "EC PRIVATE KEY":
				key, err = x509.ParseECPrivateKey(p.Bytes)
			}
			if err != nil {
				return nil, nil, errors.New("This is not a certificate in PEM or PFX format")
			}
		}
	}
	if len(cs) == 0 {
		return nil, nil, errors.New("The certificate is missing")
	}
	if key == nil {
		return nil, nil, errors.New("The private key is missing")
	}
	// What browsers do not accept would lock the user out of the web UI.
	signer, ok := key.(crypto.Signer)
	switch k := key.(type) {
	case *rsa.PrivateKey:
		ok = k.N.BitLen() >= 2048
	case *ecdsa.PrivateKey:
		ok = k.Curve == elliptic.P256() || k.Curve == elliptic.P384()
	default:
		ok = false
	}
	if !ok {
		return nil, nil, errors.New("Browsers do not support this key. Use RSA with at least 2048 bits, or ECDSA P-256 or P-384")
	}
	pub := signer.Public().(interface{ Equal(crypto.PublicKey) bool })
	i := slices.IndexFunc(cs, func(c *x509.Certificate) bool { return pub.Equal(c.PublicKey) })
	if i < 0 {
		return nil, nil, errors.New("The private key does not belong to the certificate")
	}
	leaf := cs[i]
	switch now := time.Now(); {
	case now.After(leaf.NotAfter):
		return nil, nil, fmt.Errorf("The certificate expired on %s", leaf.NotAfter.Format(time.DateOnly))
	case now.Before(leaf.NotBefore):
		return nil, nil, fmt.Errorf("The certificate is not valid before %s", leaf.NotBefore.Format(time.DateOnly))
	case len(leaf.DNSNames)+len(leaf.IPAddresses) == 0:
		return nil, nil, errors.New("The certificate contains no host name or IP address (SAN)")
	case len(leaf.ExtKeyUsage) > 0 && !slices.Contains(leaf.ExtKeyUsage, x509.ExtKeyUsageServerAuth) && !slices.Contains(leaf.ExtKeyUsage, x509.ExtKeyUsageAny):
		return nil, nil, errors.New("This certificate is not intended for servers")
	}
	// The order in the files does not matter; the root is not sent.
	chain := []*x509.Certificate{leaf}
	for c := leaf; len(chain) <= len(cs); {
		n := slices.IndexFunc(cs, func(x *x509.Certificate) bool {
			return !x.Equal(c) && bytes.Equal(x.RawSubject, c.RawIssuer) && c.CheckSignatureFrom(x) == nil
		})
		if n < 0 || bytes.Equal(cs[n].RawSubject, cs[n].RawIssuer) {
			break
		}
		c = cs[n]
		chain = append(chain, c)
	}
	return chain, signer, nil
}

// writeFile replaces the file in one step, readable for the service only.
func writeFile(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".cert-*") // mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

type certInfo struct {
	SelfSigned  bool      `json:"selfSigned"` // created by ewake-server
	File        string    `json:"file"`       // from "install -cert", otherwise empty
	Issuer      string    `json:"issuer"`
	Names       []string  `json:"names"`
	NotAfter    time.Time `json:"notAfter"`
	Fingerprint string    `json:"fingerprint"`
	Host        string    `json:"host"` // set if the address in the browser is not in the certificate
}

func (s *server) certInfo(w http.ResponseWriter, r *http.Request) {
	i, err := s.currentCert(r)
	reply(w, i, err)
}

func (s *server) currentCert(r *http.Request) (*certInfo, error) {
	c, err := s.certs.get(nil)
	if err != nil {
		return nil, err
	}
	cfg, _ := s.auth.cfg.get()
	l := c.Leaf
	i := &certInfo{SelfSigned: cfg.Cert == "", Issuer: l.Issuer.CommonName, Names: slices.Clone(l.DNSNames), NotAfter: l.NotAfter, Fingerprint: s.certs.fingerprint()}
	if i.Issuer == "" {
		i.Issuer = l.Issuer.String()
	}
	if cfg.Cert != "" && cfg.Cert != filepath.Join(s.dir, uploadedCert) {
		i.File = cfg.Cert
	}
	for _, ip := range l.IPAddresses {
		i.Names = append(i.Names, ip.String())
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if host = strings.Trim(host, "[]"); l.VerifyHostname(host) != nil {
		i.Host = host
	}
	return i, nil
}

func (s *server) certInstall(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Files    [][]byte
		Password string
	}
	if !input(w, r, 2<<20, &in) {
		return
	}
	chain, key, err := readCertificate(in.Files, in.Password)
	if err != nil {
		reply(w, nil, err)
		return
	}
	var b bytes.Buffer
	for _, c := range chain {
		pem.Encode(&b, &pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})
	}
	k, err := x509.MarshalPKCS8PrivateKey(key)
	p := filepath.Join(s.dir, uploadedCert)
	if err == nil {
		pem.Encode(&b, &pem.Block{Type: "PRIVATE KEY", Bytes: k})
		err = writeFile(p, b.Bytes())
	}
	if err == nil {
		err = s.auth.cfg.set(func(c *config) { c.Cert, c.Key = p, p })
	}
	s.certChanged(w, r, "certificate installed", err)
}

// certReset returns to the self-signed certificate.
func (s *server) certReset(w http.ResponseWriter, r *http.Request) {
	err := s.auth.cfg.set(func(c *config) { c.Cert, c.Key = "", "" })
	if err == nil {
		if err = os.Remove(filepath.Join(s.dir, uploadedCert)); errors.Is(err, os.ErrNotExist) {
			err = nil
		}
	}
	s.certChanged(w, r, "certificate removed", err)
}

func (s *server) certChanged(w http.ResponseWriter, r *http.Request, what string, err error) {
	if err != nil {
		reply(w, nil, fmt.Errorf("Saving failed: %w", err))
		return
	}
	i, err := s.currentCert(r)
	if err == nil {
		log.Printf("%s from %s, SHA-256 %s", what, r.RemoteAddr, i.Fingerprint)
	}
	w.Header().Set("Connection", "close") // the browser gets the new certificate with the next connection
	reply(w, i, err)
}
