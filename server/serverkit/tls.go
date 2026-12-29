package serverkit

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"time"
)

const (
	// certSerialBits is the bit length of the self-signed certificate serial number.
	certSerialBits = 128
	// certFileMode is the permission of the written Azure certificate; the
	// tools that read it run as the same user, like for the admin token.
	certFileMode = 0o600
	// pemCertificate is the PEM block type of a certificate.
	pemCertificate = "CERTIFICATE"
)

// tlsConfig returns the TLS config for the Azure HTTPS endpoint. If the user
// supplied a cert/key pair we load it; otherwise we mint a self-signed cert in
// memory covering localhost, the loopback IPs, the bind host, and any extra
// --tls-host SANs.
func tlsConfig(cfg *Config, addr string) (*tls.Config, error) {
	if cfg.TLSCert != "" {
		cert, err := tls.LoadX509KeyPair(cfg.TLSCert, cfg.TLSKey)
		if err != nil {
			return nil, err
		}

		return &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}}, nil
	}

	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = cfg.Host
	}

	cert, err := selfSignedCert(append([]string{"localhost", host}, cfg.TLSHosts...))
	if err != nil {
		return nil, err
	}

	return &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}}, nil
}

// selfSignedCert generates an in-memory self-signed certificate valid for the
// given hosts (DNS names and/or IP literals). It is a convenience for local
// development only; clients must trust it or skip verification.
func selfSignedCert(hosts []string) (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}

	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), certSerialBits))
	if err != nil {
		return tls.Certificate{}, err
	}

	tmpl := x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{Organization: []string{"cloudemu local"}},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().AddDate(1, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	// Always cover the loopback IPs so https://127.0.0.1 / [::1] verify.
	tmpl.IPAddresses = append(tmpl.IPAddresses, net.ParseIP(loopbackIPv4), net.IPv6loopback)

	seen := map[string]bool{}
	for _, h := range hosts {
		if h == "" || seen[h] {
			continue
		}

		seen[h] = true

		if ip := net.ParseIP(h); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else {
			tmpl.DNSNames = append(tmpl.DNSNames, h)
		}
	}

	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}

	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return tls.Certificate{}, err
	}

	certPEM := pem.EncodeToMemory(&pem.Block{Type: pemCertificate, Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("assemble keypair: %w", err)
	}

	return cert, nil
}

// writeCertFile writes a certificate chain (DER) as PEM to path, so local
// tools (the cloudemu snapshot, net and cost commands, or an SDK's CA bundle)
// can trust the Azure listener's certificate, self-signed or not.
func writeCertFile(path string, chain [][]byte) error {
	var buf bytes.Buffer

	for _, der := range chain {
		if err := pem.Encode(&buf, &pem.Block{Type: pemCertificate, Bytes: der}); err != nil {
			return err
		}
	}

	return os.WriteFile(path, buf.Bytes(), certFileMode)
}
