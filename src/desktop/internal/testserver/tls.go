// SPDX-License-Identifier: GPL-3.0-or-later

package testserver

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	cryptorand "crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"log"
	"math/big"
	"net"
	"time"
)

// NewTLS starts an HTTPS server with a new self-signed certificate for 127.0.0.1 and localhost.
// Nothing trusts it by default, as with a test site's own certificate. Every call makes a
// different certificate, so trusting one server's never trusts another's. CertPEM returns it,
// for a test that trusts it on purpose (--ca-cert).
func NewTLS() *Server {
	s := newServer()
	cert, certPEM := selfSigned()
	s.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	s.Config.ErrorLog = log.New(io.Discard, "", 0) // rejected handshakes are what tests expect
	s.certPEM = certPEM
	s.StartTLS()
	return s
}

// CertPEM is a NewTLS server's certificate in PEM form; nil for a plain HTTP server.
func (s *Server) CertPEM() []byte { return s.certPEM }

// selfSigned makes a certificate that is its own CA, so adding it to a pool trusts it.
func selfSigned() (tls.Certificate, []byte) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), cryptorand.Reader)
	if err != nil {
		panic(err)
	}
	serial, _ := cryptorand.Int(cryptorand.Reader, big.NewInt(1<<62))
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "hubdl test server"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback},
		DNSNames:              []string{"localhost"},
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(cryptorand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		panic(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}
