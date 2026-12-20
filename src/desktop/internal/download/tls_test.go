// SPDX-License-Identifier: GPL-3.0-or-later

package download

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

func tlsServer(t *testing.T) *testserver.Server {
	t.Helper()
	s := testserver.NewTLS()
	t.Cleanup(s.Close)
	return s
}

func caFile(t *testing.T, pemData []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(path, pemData, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// Spec #11: a self-signed certificate fails by default, with Go's clear reason, and no retries.
func TestSelfSignedFailsByDefault(t *testing.T) {
	s := tlsServer(t)
	url := s.Handle("/v.mp4", &testserver.File{Content: testserver.Bytes(64 * 1024)})
	res, err, dir := fetch(t, Request{URL: url + "?sig=SECRET123", Connections: 2, Retries: 3}, fast)
	if err == nil || !strings.Contains(err.Error(), "certificate signed by unknown authority") {
		t.Fatalf("err = %v", err)
	}
	if res.Requests != 1 {
		t.Fatalf("%d requests; a certificate error isn't worth retrying", res.Requests)
	}
	assertEmptyDir(t, dir)
}

// Error messages name the host, never the URL: a signed URL's query is a secret (T4 rule). Go's
// own errors repeat the whole URL, so the downloader strips it.
func TestErrorsNeverShowTheURL(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close()
	s := tlsServer(t)
	for _, url := range []string{
		"http://" + addr + "/v.mp4?sig=SECRET123",                                                // connection refused
		s.Handle("/v.mp4", &testserver.File{Content: testserver.Bytes(1024)}) + "?sig=SECRET123", // bad certificate
	} {
		_, err, _ := fetch(t, Request{URL: url}, fast)
		if err == nil || strings.Contains(err.Error(), "SECRET") || strings.Contains(err.Error(), "/v.mp4") {
			t.Fatalf("err = %v", err)
		}
	}
}

// --ca-cert trusts that one certificate on top of the normal roots, and nothing more: a different
// self-signed server still fails.
func TestCACertTrustsOnlyThatCertificate(t *testing.T) {
	trusted, other := tlsServer(t), tlsServer(t)
	pool, err := LoadCA(caFile(t, trusted.CertPEM()))
	if err != nil {
		t.Fatal(err)
	}
	opts := fast
	opts.RootCAs = pool
	content := testserver.Bytes(256 * 1024)
	res, err, _ := fetch(t, Request{URL: trusted.Handle("/a.bin", &testserver.File{Content: content}), Connections: 4, MinPartSize: 64 * 1024}, opts)
	if err != nil {
		t.Fatal(err)
	}
	assertFile(t, res.Path, content)

	_, err, _ = fetch(t, Request{URL: other.Handle("/b.bin", &testserver.File{Content: content})}, opts)
	if err == nil || !strings.Contains(err.Error(), "certificate signed by unknown authority") {
		t.Fatalf("the other server's certificate: err = %v", err)
	}
}

// --insecure accepts any certificate.
func TestInsecureAcceptsAnyCertificate(t *testing.T) {
	s := tlsServer(t)
	opts := fast
	opts.InsecureSkipVerify = true
	content := testserver.Bytes(128 * 1024)
	res, err, _ := fetch(t, Request{URL: s.Handle("/a.bin", &testserver.File{Content: content}), Connections: 2, MinPartSize: 64 * 1024}, opts)
	if err != nil {
		t.Fatal(err)
	}
	assertFile(t, res.Path, content)
}

func TestLoadCAErrors(t *testing.T) {
	if _, err := LoadCA(filepath.Join(t.TempDir(), "missing.pem")); err == nil {
		t.Fatal("a missing file loaded")
	}
	if _, err := LoadCA(caFile(t, []byte("not a certificate"))); err == nil || !strings.Contains(err.Error(), "no certificate") {
		t.Fatalf("a file without certificates: %v", err)
	}
	if _, err := LoadCA(caFile(t, []byte("-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n"))); err == nil {
		t.Fatal("a broken certificate loaded")
	}
}

// A part request can meet a certificate error too, when the server's certificate changes
// mid-download (a load balancer with mixed certificates). Retrying gets the same certificate, so
// it's final; network errors stay retryable.
func TestCertificateErrorsAreNotRetried(t *testing.T) {
	for _, err := range []error{
		&tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}},
		fmt.Errorf("bytes from 0: %w", x509.HostnameError{Host: "a.test"}),
		x509.CertificateInvalidError{Reason: x509.Expired},
	} {
		if retryable(err) {
			t.Errorf("%v is retried", err)
		}
	}
	if !retryable(&net.OpError{Op: "read", Err: errors.New("connection reset")}) {
		t.Fatal("a reset connection isn't retried any more")
	}
}
