package authkit

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/doug-martin/goqu/v9"
	"github.com/google/uuid"
)

const year = 365 * 24 * time.Hour

var errBadCert = errors.New("invalid or expired certificate material")

func encode(kind string, der []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}))
}

func (s *Store) pair(name string) (tls.Certificate, error) {
	path := filepath.Join(s.dir, name+"-private.pem")
	if err := private(path, false); err != nil {
		return tls.Certificate{}, err
	}
	return tls.LoadX509KeyPair(path, path)
}

func (s *Store) save(name string, result map[string]string) (map[string]string, error) {
	f, err := os.CreateTemp(s.dir, ".new")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(result["cert"] + result["key"])
	if err = errors.Join(err, f.Close()); err != nil {
		return nil, err
	}
	var tx *goqu.TxDatabase
	if name == "ca" {
		tx, err = s.q.Begin()
		if err != nil {
			return nil, err
		}
		defer tx.Rollback()
		if _, err = tx.Update("certs").Prepared(true).Set(goqu.Record{"revoked": s.now().UnixNano()}).
			Where(goqu.Ex{"builtin": 1, "revoked": nil}).Executor().Exec(); err != nil {
			return nil, err
		}
	}
	if err = os.Rename(f.Name(), filepath.Join(s.dir, name+"-private.pem")); err != nil {
		return nil, err
	}
	if tx != nil {
		// Existing TLS listeners still trust the previous CA until restart.
		err = tx.Commit()
		s.blockBuiltin = err != nil
		if err != nil {
			return nil, err
		}
	}
	delete(result, "key")
	return result, nil
}

func (s *Store) mint(t *x509.Certificate, public crypto.PublicKey) (map[string]string, error) {
	result := map[string]string{}
	var signer crypto.PrivateKey
	if public == nil {
		pub, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		der, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			return nil, err
		}
		public, signer = pub, key
		result["key"] = encode("PRIVATE KEY", der)
	}
	parent := t
	now := s.now()
	t.NotBefore = now.Add(-time.Minute)
	if !t.IsCA {
		ca, err := s.pair("ca")
		if err != nil {
			return nil, err
		}
		parent, signer = ca.Leaf, ca.PrivateKey
		if now.Before(parent.NotBefore) {
			return nil, errBadCert
		}
		if parent.NotAfter.Before(t.NotAfter) {
			t.NotAfter = parent.NotAfter
		}
		result["ca"] = encode("CERTIFICATE", parent.Raw)
	}
	if !t.NotAfter.Truncate(time.Second).After(now) {
		return nil, errBadCert
	}
	der, err := x509.CreateCertificate(rand.Reader, t, parent, public, signer)
	if err != nil {
		return nil, err
	}
	result["cert"] = encode("CERTIFICATE", der)
	return result, nil
}

func (s *Store) rotate() (map[string]string, error) {
	result, err := s.mint(&x509.Certificate{Subject: pkix.Name{CommonName: "Tariboy CA " + rand.Text()}, BasicConstraintsValid: true, IsCA: true, MaxPathLenZero: true, KeyUsage: x509.KeyUsageCertSign, NotAfter: s.now().Add(otherwise(s.o.CALife, 10*year))}, nil)
	if err != nil {
		return nil, err
	}
	result["ca"] = result["cert"]
	return s.save("ca", result)
}

var label = regexp.MustCompile("^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$")

func (s *Store) renew() (map[string]string, error) {
	if s.o.ServerCert != "" || s.o.ServerKey != "" {
		return nil, errors.New("replace external server files manually")
	}
	t := &x509.Certificate{KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, NotAfter: s.now().Add(otherwise(s.o.ServerLife, year))}
	for name := range strings.SplitSeq(s.o.ServerNames, ",") {
		name = strings.TrimSpace(name)
		if ip := net.ParseIP(name); ip != nil {
			if ip.IsUnspecified() {
				return nil, errBadCert
			}
			t.IPAddresses = append(t.IPAddresses, ip)
		} else {
			for part := range strings.SplitSeq(name, ".") {
				if len(name) > 253 || !label.MatchString(part) {
					return nil, errors.New("supply server_names DNS or IP SANs")
				}
			}
			t.DNSNames = append(t.DNSNames, name)
		}
	}
	result, err := s.mint(t, nil)
	if err != nil {
		return nil, err
	}
	return s.save("server", result)
}

func (s *Store) roots() (*x509.CertPool, error) {
	pool := x509.NewCertPool()
	if s.o.ClientCA != "" {
		data, err := os.ReadFile(s.o.ClientCA)
		if err != nil {
			return nil, err
		}
		for {
			block, rest := pem.Decode(data)
			if block == nil || block.Type != "CERTIFICATE" {
				return nil, errBadCert
			}
			ca, err := x509.ParseCertificate(block.Bytes)
			now := s.now()
			if err != nil || !ca.IsCA || now.Before(ca.NotBefore) || !now.Before(ca.NotAfter) {
				return nil, errBadCert
			}
			pool.AddCert(ca)
			data = bytes.TrimSpace(rest)
			if len(data) == 0 {
				break
			}
		}
	}
	return pool, nil
}

func (s *Store) TLS() (*tls.Config, error) {
	ca, err := s.pair("ca")
	if err != nil {
		return nil, err
	}
	now := s.now()
	if !ca.Leaf.IsCA || now.Before(ca.Leaf.NotBefore) || !now.Before(ca.Leaf.NotAfter) {
		return nil, errBadCert
	}
	roots, err := s.roots()
	if err != nil {
		return nil, err
	}
	roots.AddCert(ca.Leaf)
	var server tls.Certificate
	if s.o.ServerCert != "" || s.o.ServerKey != "" {
		server, err = tls.LoadX509KeyPair(s.o.ServerCert, s.o.ServerKey)
	} else {
		server, err = s.pair("server")
		if err == nil {
			err = server.Leaf.CheckSignatureFrom(ca.Leaf)
		}
	}
	if err != nil {
		return nil, err
	}
	if err = validateServer(server, now); err != nil {
		return nil, err
	}
	return &tls.Config{Certificates: []tls.Certificate{server}, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: roots, MinVersion: tls.VersionTLS13, Time: s.now,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return ErrDenied
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			_, err := s.owner(cs.PeerCertificates[0])
			return err
		}}, nil
}

func validateServer(server tls.Certificate, now time.Time) error {
	leaf := server.Leaf
	if leaf.IsCA || len(leaf.DNSNames)+len(leaf.IPAddresses) == 0 {
		return errBadCert
	}
	chain := x509.NewCertPool()
	for _, raw := range server.Certificate[1:] {
		c, err := x509.ParseCertificate(raw)
		if err != nil || !c.IsCA || leaf.CheckSignatureFrom(c) != nil {
			return errBadCert
		}
		chain.AddCert(leaf)
		leaf = c
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	_, err := server.Leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: chain, CurrentTime: now})
	return err
}

func csrPublic(data string) (crypto.PublicKey, error) {
	b, _ := pem.Decode([]byte(data))
	if b == nil || b.Type != "CERTIFICATE REQUEST" {
		return nil, errBadCert
	}
	csr, err := x509.ParseCertificateRequest(b.Bytes)
	if err != nil || len(csr.Extensions) != 0 || csr.CheckSignature() != nil {
		return nil, errBadCert
	}
	switch key := csr.PublicKey.(type) {
	case ed25519.PublicKey, *ecdsa.PublicKey:
	case *rsa.PublicKey:
		if key.N.BitLen() < 2048 || key.N.BitLen() > 8192 {
			return nil, errBadCert
		}
	default:
		return nil, errBadCert
	}
	return csr.PublicKey, nil
}

func (s *Store) issue(owner string, r Request) (map[string]string, error) {
	if r.Action == "cert.import" {
		return s.register(owner, r.Name, map[string]string{"cert": r.PEM}, false)
	}
	var public crypto.PublicKey
	if r.Action == "cert.sign" {
		var err error
		public, err = csrPublic(r.PEM)
		if err != nil {
			return nil, err
		}
	}
	result, err := s.mint(&x509.Certificate{Subject: pkix.Name{CommonName: owner}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, NotAfter: s.now().Add(otherwise(s.o.ClientLife, year))}, public)
	if err != nil {
		return nil, err
	}
	return s.register(owner, r.Name, result, true)
}

func (s *Store) register(owner, name string, result map[string]string, builtin bool) (map[string]string, error) {
	b, rest := pem.Decode([]byte(result["cert"]))
	if b == nil || b.Type != "CERTIFICATE" {
		return nil, errBadCert
	}
	leaf, err := x509.ParseCertificate(b.Bytes)
	if err != nil || leaf.IsCA {
		return nil, errBadCert
	}
	roots, err := s.roots()
	if err != nil {
		return nil, err
	}
	if builtin {
		roots.AppendCertsFromPEM([]byte(result["ca"]))
	}
	intermediates := x509.NewCertPool()
	intermediates.AppendCertsFromPEM(rest)
	now := s.now()
	chains, err := leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: intermediates, CurrentTime: now, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}})
	if err != nil {
		return nil, errBadCert
	}
	expires := leaf.NotAfter
	for _, c := range chains[0] {
		if c.NotAfter.Before(expires) {
			expires = c.NotAfter
		}
	}
	fp := digest(leaf.Raw)
	id := "cert_" + uuid.NewString()
	if _, err = s.q.Update("certs").Prepared(true).Set(goqu.Record{"revoked": now.UnixNano()}).
		Where(goqu.Ex{"owner": owner, "revoked": nil}, goqu.C("expires").Lte(now.UnixNano())).Executor().Exec(); err != nil {
		return nil, err
	}
	_, err = s.q.Insert("certs").Prepared(true).Rows(goqu.Record{
		"id": id, "owner": owner, "name": name, "fingerprint": fp, "builtin": builtin,
		"serial": leaf.SerialNumber.String(), "issuer": leaf.Issuer.String(),
		"created": now.UnixNano(), "expires": expires.UnixNano(),
	}).Executor().Exec()
	if err != nil {
		return nil, errors.New("cannot register certificate or device name")
	}
	if !builtin {
		delete(result, "cert")
	}
	result["id"] = id
	result["fingerprint"] = hex.EncodeToString(fp)
	return result, nil
}
