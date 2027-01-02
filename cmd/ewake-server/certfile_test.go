package main

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"software.sslmate.com/src/go-pkcs12"
)

type testCA struct {
	root, mid       *x509.Certificate
	rootKey, midKey crypto.Signer
}

func sign(t *testing.T, c, parent *x509.Certificate, pub crypto.PublicKey, key crypto.Signer) *x509.Certificate {
	t.Helper()
	c.SerialNumber = big.NewInt(time.Now().UnixNano())
	if c.NotBefore.IsZero() {
		c.NotBefore = time.Now().Add(-time.Hour)
	}
	if c.NotAfter.IsZero() {
		c.NotAfter = time.Now().AddDate(1, 0, 0)
	}
	der, err := x509.CreateCertificate(rand.Reader, c, parent, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	c, err = x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func ecKey() *ecdsa.PrivateKey {
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	return k
}

func newCA(t *testing.T) testCA {
	a := testCA{rootKey: ecKey(), midKey: ecKey()}
	ca := func(n string) *x509.Certificate {
		return &x509.Certificate{Subject: pkix.Name{CommonName: n}, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	}
	r := ca("Test Root")
	a.root = sign(t, r, r, a.rootKey.Public(), a.rootKey)
	a.mid = sign(t, ca("Test Intermediate"), a.root, a.midKey.Public(), a.rootKey)
	return a
}

func (a testCA) leaf(t *testing.T, k crypto.Signer, change func(*x509.Certificate)) *x509.Certificate {
	c := &x509.Certificate{Subject: pkix.Name{CommonName: "ewake.test"}, DNSNames: []string{"ewake.test"}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	if change != nil {
		change(c)
	}
	return sign(t, c, a.mid, k.Public(), a.midKey)
}

func certPEM(cs ...*x509.Certificate) (b []byte) {
	for _, c := range cs {
		b = append(b, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})...)
	}
	return b
}

func keyPEM(k any) []byte {
	b, _ := x509.MarshalPKCS8PrivateKey(k)
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: b})
}

func TestReadCertificate(t *testing.T) {
	a, k := newCA(t), ecKey()
	leaf := a.leaf(t, k, nil)
	rk, _ := rsa.GenerateKey(rand.Reader, 2048)
	rl := a.leaf(t, rk, nil)
	pfx, err := pkcs12.Modern.Encode(k, leaf, []*x509.Certificate{a.mid, a.root}, "secret")
	if err != nil {
		t.Fatal(err)
	}
	old, err := pkcs12.LegacyDES.Encode(rk, rl, []*x509.Certificate{a.mid}, "")
	if err != nil {
		t.Fatal(err)
	}
	ek, _ := x509.MarshalECPrivateKey(k)
	rsaPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(rk)})
	for name, f := range map[string]struct {
		files [][]byte
		pw    string
		want  *x509.Certificate
	}{
		"any order, one file":  {[][]byte{append(certPEM(a.root, a.mid, leaf), keyPEM(k)...)}, "", leaf},
		"separate files":       {[][]byte{keyPEM(k), certPEM(a.mid), certPEM(leaf)}, "", leaf},
		"DER, EC PRIVATE KEY":  {[][]byte{leaf.Raw, a.mid.Raw, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: ek})}, "", leaf},
		"RSA PRIVATE KEY":      {[][]byte{certPEM(rl, a.mid), rsaPEM}, "", rl},
		"PFX with password":    {[][]byte{pfx}, "secret", leaf},
		"old PFX, no password": {[][]byte{old}, "", rl},
	} {
		c, key, err := readCertificate(f.files, f.pw)
		if err != nil {
			t.Errorf("%s: %v", name, err)
		} else if len(c) != 2 || !c[0].Equal(f.want) || !c[1].Equal(a.mid) || key == nil {
			t.Errorf("%s: wrong chain, %d certificates", name, len(c))
		}
	}

	_, ed, _ := ed25519.GenerateKey(nil)
	small, _ := ecdsa.GenerateKey(elliptic.P224(), rand.Reader)
	bad := func(change func(*x509.Certificate)) [][]byte {
		return [][]byte{certPEM(a.leaf(t, k, change)), keyPEM(k)}
	}
	for want, f := range map[string][][]byte{
		"Wrong password":         {pfx},
		"not a certificate":      {[]byte("hello")},
		"certificate is missing": {keyPEM(k)},
		"key is missing":         {certPEM(leaf)},
		"does not belong":        {certPEM(leaf), keyPEM(ecKey())},
		"do not support":         {certPEM(a.leaf(t, ed, nil)), keyPEM(ed)},
		"do not support this":    {certPEM(a.leaf(t, small, nil)), keyPEM(small)},
		"protected by":           {certPEM(leaf), pem.EncodeToMemory(&pem.Block{Type: "ENCRYPTED PRIVATE KEY", Bytes: []byte{1}})},
		"expired on": bad(func(c *x509.Certificate) {
			c.NotBefore, c.NotAfter = time.Now().AddDate(-1, 0, 0), time.Now().Add(-time.Hour)
		}),
		"not valid before": bad(func(c *x509.Certificate) { c.NotBefore = time.Now().Add(time.Hour) }),
		"(SAN)":            bad(func(c *x509.Certificate) { c.DNSNames, c.IPAddresses = nil, nil }),
		"not intended":     bad(func(c *x509.Certificate) { c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth} }),
	} {
		if _, _, err := readCertificate(f, ""); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q expected: %v", want, err)
		}
	}
}

// Install and reset while the server runs.
func TestInstallCertificate(t *testing.T) {
	dir := t.TempDir()
	newConfigFile(dir).set(func(c *config) { c.Listen, c.Hash = "127.0.0.1:18444", hashPassword(testPassword) })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, dir) }()
	defer func() { cancel(); <-done }()
	if err := answers("127.0.0.1:18444"); err != nil {
		t.Fatal(err)
	}
	const to = "https://127.0.0.1:18444"
	a, k := newCA(t), ecKey()
	pool := x509.NewCertPool()
	pool.AddCert(a.root)
	trusted := func() error { // like a browser that knows the root only
		c, err := tls.Dial("tcp", "127.0.0.1:18444", &tls.Config{RootCAs: pool})
		if err == nil {
			c.Close()
		}
		return err
	}
	if trusted() == nil {
		t.Fatal("self-signed certificate trusted")
	}
	c := browserFor(&http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}})
	signIn(t, c, to, testPassword)
	info := func() (i certInfo) {
		r, err := c.Get(to + "/certificate")
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		json.NewDecoder(r.Body).Decode(&struct{ Result *certInfo }{&i})
		return i
	}
	first := info()
	if !first.SelfSigned || first.Host != "" || first.Fingerprint == "" {
		t.Fatalf("%+v", first)
	}
	body, _ := json.Marshal(map[string]any{"files": [][]byte{certPEM(a.leaf(t, k, nil), a.mid), keyPEM(k)}, "password": ""})
	if st, got := post(t, c, to+"/certificate", `{"files":["aGVsbG8="]}`); st != 200 || !strings.Contains(got, "not a certificate") {
		t.Fatal(st, got)
	}
	if i := info(); i.Fingerprint != first.Fingerprint {
		t.Fatal("a wrong file changed the certificate")
	}
	if _, got := post(t, c, to+"/certificate", string(body)); strings.Contains(got, `"error"`) {
		t.Fatal(got)
	}
	if err := trusted(); err != nil {
		t.Fatal(err)
	}
	if i := info(); i.SelfSigned || i.File != "" || i.Issuer != "Test Intermediate" || i.Names[0] != "ewake.test" {
		t.Fatalf("%+v", i)
	}
	p := filepath.Join(dir, uploadedCert)
	if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatal(fi, err)
	}
	// still there after a restart
	if s, err := newCerts(dir, newConfigFile(dir)); err != nil || s.self {
		t.Fatal("not kept", err)
	}
	if _, got := post(t, c, to+"/certificate/reset", "{}"); strings.Contains(got, `"error"`) {
		t.Fatal(got)
	}
	if i := info(); i.Fingerprint != first.Fingerprint || !i.SelfSigned {
		t.Fatalf("%+v", i)
	}
	if _, err := os.Stat(p); err == nil {
		t.Error("the file with the key is still there")
	}
}
