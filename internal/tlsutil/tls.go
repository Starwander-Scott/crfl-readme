package tlsutil

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"strings"
)

// CertPair associates a certificate file with its private key file.
type CertPair struct {
	CertFile string
	KeyFile  string
}

// ParseCertSpec parses "cert:key,cert:key" into individual pairs.
func ParseCertSpec(spec string) ([]CertPair, error) {
	parts := strings.Split(spec, ",")
	result := make([]CertPair, 0, len(parts))
	for _, p := range parts {
		kv := strings.SplitN(strings.TrimSpace(p), ":", 2)
		if len(kv) != 2 {
			return nil, fmt.Errorf("invalid cert spec %q: expected cert:key", p)
		}
		certFile := strings.TrimSpace(kv[0])
		keyFile := strings.TrimSpace(kv[1])
		if certFile == "" || keyFile == "" {
			return nil, fmt.Errorf("invalid cert spec %q: empty cert or key path", p)
		}
		result = append(result, CertPair{CertFile: certFile, KeyFile: keyFile})
	}
	return result, nil
}

// ServerConfig loads certificates and builds a *tls.Config suitable for crfls.
func ServerConfig(pairs []CertPair) (*tls.Config, error) {
	certs := make([]tls.Certificate, 0, len(pairs))
	nameToCert := make(map[string]*tls.Certificate)

	for i, p := range pairs {
		cert, err := tls.LoadX509KeyPair(p.CertFile, p.KeyFile)
		if err != nil {
			return nil, fmt.Errorf("load cert pair %d (%s): %w", i, p.CertFile, err)
		}
		certs = append(certs, cert)
		// Index by DNS SANs for SNI matching.
		x509Cert, err := x509.ParseCertificate(cert.Certificate[0])
		if err != nil {
			continue
		}
		for _, dns := range x509Cert.DNSNames {
			nameToCert[dns] = &certs[len(certs)-1]
		}
	}

	return &tls.Config{
		Certificates: certs,
		MinVersion:   tls.VersionTLS12,
		ClientAuth:   tls.NoClientCert,
		GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			if c, ok := nameToCert[hello.ServerName]; ok {
				return c, nil
			}
			return &certs[0], nil
		},
	}, nil
}

// ClientConfig returns a tls.Config suitable for crflc.
func ClientConfig() *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
	}
}
