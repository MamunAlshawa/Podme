package store

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"time"
)

const (
	serveCertDirName = "serve-tls"
	serveCertFile    = "server.crt"
	serveKeyFile     = "server.key"
	serveCAFile      = "ui-ca.crt"
	// caddyUICAFile is the CA path inside the Caddy container's /run/caddy
	// mount, used by reverse_proxy's TLS transport.
	caddyUICAFile = "/run/caddy/" + serveCAFile
)

func serveTLSDir() (string, error) {
	return configPathFor(serveCertDirName)
}

func serveCAHostPath() (string, error) {
	return configPathFor("caddy", caddyAdminDir, serveCAFile)
}

func serveCertPaths() (certPath, keyPath, caPath string, err error) {
	dir, err := serveTLSDir()
	if err != nil {
		return "", "", "", err
	}
	caPath, err = serveCAHostPath()
	if err != nil {
		return "", "", "", err
	}
	return filepath.Join(dir, serveCertFile), filepath.Join(dir, serveKeyFile), caPath, nil
}

// ServeTLSCAPath returns the host path of the CA certificate Caddy trusts for
// the UI backend.
func ServeTLSCAPath() (string, error) {
	return serveCAHostPath()
}

// ServeTLSCertificateFiles returns the leaf certificate and key paths for the
// HTTPS UI backend.
func ServeTLSCertificateFiles() (string, string, error) {
	certPath, keyPath, _, err := serveCertPaths()
	return certPath, keyPath, err
}

// EnsureServeTLS creates (or reuses) a private CA and leaf certificate for the
// loopback UI backend. Caddy trusts only this CA; a local user who preempts the
// port cannot present a valid certificate and receive the login password or
// spoof /api/health.
func EnsureServeTLS() error {
	certPath, keyPath, caPath, err := serveCertPaths()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(certPath), 0o750); err != nil {
		return fmt.Errorf("creating the UI TLS directory: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(caPath), 0o750); err != nil {
		return fmt.Errorf("creating the Caddy run directory: %w", err)
	}
	if serveTLSValid(certPath, keyPath, caPath) {
		return nil
	}

	now := time.Now()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return fmt.Errorf("generating UI CA key: %w", err)
	}
	caSerial, err := randomSerial()
	if err != nil {
		return err
	}
	caTemplate := &x509.Certificate{
		SerialNumber:          caSerial,
		Subject:               pkix.Name{CommonName: "Podme UI Local CA", Organization: []string{"Podme"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(10, 0, 0),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		return fmt.Errorf("creating UI CA certificate: %w", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		return err
	}
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return fmt.Errorf("generating UI TLS key: %w", err)
	}
	leafSerial, err := randomSerial()
	if err != nil {
		return err
	}
	leafTemplate := &x509.Certificate{
		SerialNumber: leafSerial,
		Subject:      pkix.Name{CommonName: "Podme web UI", Organization: []string{"Podme"}},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.AddDate(1, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTemplate, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		return fmt.Errorf("creating UI TLS certificate: %w", err)
	}
	leafPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})
	keyDER, err := x509.MarshalECPrivateKey(leafKey)
	if err != nil {
		return fmt.Errorf("encoding UI TLS key: %w", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	if err := writeFileAtomic(caPath, caPEM, 0o644); err != nil {
		return fmt.Errorf("writing the UI CA certificate: %w", err)
	}
	if err := writeFileAtomic(certPath, leafPEM, 0o600); err != nil {
		return fmt.Errorf("writing the UI TLS certificate: %w", err)
	}
	if err := writeFileAtomic(keyPath, keyPEM, 0o600); err != nil {
		return fmt.Errorf("writing the UI TLS key: %w", err)
	}
	return nil
}

func randomSerial() (*big.Int, error) {
	limit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, limit)
	if err != nil {
		return nil, fmt.Errorf("generating certificate serial: %w", err)
	}
	if serial.Sign() == 0 {
		serial = big.NewInt(1)
	}
	return serial, nil
}

func serveTLSValid(certPath, keyPath, caPath string) bool {
	caPEM, err := os.ReadFile(caPath)
	if err != nil {
		return false
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return false
	}
	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return false
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return false
	}
	now := time.Now()
	if now.Before(leaf.NotBefore) || leaf.NotAfter.Before(now.AddDate(0, 0, 30)) {
		return false
	}
	if _, err := leaf.Verify(x509.VerifyOptions{
		Roots:     pool,
		DNSName:   "127.0.0.1",
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}); err != nil {
		// Verify may reject an IP DNSName in some Go versions; verify chain and
		// SAN explicitly as a fallback.
		if _, err2 := leaf.Verify(x509.VerifyOptions{
			Roots:     pool,
			KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		}); err2 != nil {
			return false
		}
		if !hasIP(leaf, net.ParseIP("127.0.0.1")) || !hasIP(leaf, net.ParseIP("::1")) {
			return false
		}
	}
	return true
}

func hasIP(cert *x509.Certificate, want net.IP) bool {
	for _, ip := range cert.IPAddresses {
		if ip.Equal(want) {
			return true
		}
	}
	return false
}

// ServeTLSConfig returns the RootCAs pool and server name for a client that
// verifies the loopback UI backend.
func ServeTLSConfig() (*x509.CertPool, error) {
	caPath, err := ServeTLSCAPath()
	if err != nil {
		return nil, err
	}
	caPEM, err := os.ReadFile(caPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if err := EnsureServeTLS(); err != nil {
				return nil, err
			}
			caPEM, err = os.ReadFile(caPath)
		}
		if err != nil {
			return nil, err
		}
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, fmt.Errorf("UI CA certificate is invalid")
	}
	return pool, nil
}
