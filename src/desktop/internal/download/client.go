// SPDX-License-Identifier: GPL-3.0-or-later

package download

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net/url"
	"os"
)

// LoadCA reads a PEM file of extra CA certificates (a batch's caCert) and returns the system
// roots plus those. On Windows a pool from SystemCertPool keeps verifying with Windows' own roots,
// and the added certificates are tried as well: they come on top, they don't replace.
func LoadCA(path string) (*x509.CertPool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	pool, err := x509.SystemCertPool()
	if err != nil {
		pool = x509.NewCertPool()
	}
	n := 0
	for rest := data; ; {
		var block *pem.Block
		if block, rest = pem.Decode(rest); block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		pool.AddCert(cert)
		n++
	}
	if n == 0 {
		return nil, fmt.Errorf("%s: no certificate in PEM form (-----BEGIN CERTIFICATE-----)", path)
	}
	return pool, nil
}

// tlsConfig is the client's TLS setup: nil (Go's defaults, the system roots) unless a batch
// trusts an extra CA or turned verification off.
func tlsConfig(o Options) *tls.Config {
	if o.RootCAs == nil && !o.InsecureSkipVerify {
		return nil
	}
	return &tls.Config{RootCAs: o.RootCAs, InsecureSkipVerify: o.InsecureSkipVerify}
}

// withoutURL drops the URL that Go's client errors repeat ("Get \"https://…?sig=…\": …"):
// error messages name the host only, since a signed URL's query is a secret. The cause stays,
// so errors.As still finds timeouts and certificate errors.
func withoutURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

// certificateError: the server's certificate failed verification. Asking again gets the same
// certificate, so it isn't retried.
func certificateError(err error) bool {
	var verify *tls.CertificateVerificationError
	var unknown x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError
	var host x509.HostnameError
	return errors.As(err, &verify) || errors.As(err, &unknown) || errors.As(err, &invalid) || errors.As(err, &host)
}
