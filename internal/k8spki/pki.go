// Package k8spki is the certificate authority the emulated Kubernetes data
// plane is served with and that every managed Kubernetes control plane (EKS,
// AKS, ARO, ROSA, GKE) advertises to clients.
//
// The CA a cluster advertises has to certify the data plane the cluster points
// at, or a client that trusts only that CA fails the TLS handshake. So one
// Authority both signs the serving certificates and is advertised.
package k8spki

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"slices"
	"strings"
	"time"
)

const (
	rsaKeyBits   = 2048
	caValidYears = 10
	serialBits   = 128
	// leafValidDays caps the serving (leaf) certificate's validity. Go 1.23+
	// crypto/x509 (and the clients built on it, e.g. `oc`) reject an end-entity
	// certificate whose validity exceeds 825 days as non-standards-compliant —
	// even under InsecureSkipVerify. 397 days stays under both that limit and
	// the CA/Browser Forum's 398-day maximum, so the emulator's serving cert is
	// accepted by strict TLS clients. (The CA itself may remain long-lived.)
	leafValidDays = 397

	pemCertificate = "CERTIFICATE"
	pemPrivateKey  = "PRIVATE KEY"
)

var errAuthority = errors.New("k8spki: invalid certificate authority")

// Authority is one certificate authority with its private key. It never changes
// after it is made, so it is safe for concurrent use.
type Authority struct {
	cert    *x509.Certificate
	certPEM []byte
	key     *rsa.PrivateKey
	// leafKey is the key of every serving certificate. It is not saved.
	leafKey *ecdsa.PrivateKey
}

// authorityJSON is the saved form of an Authority.
type authorityJSON struct {
	Certificate string `json:"certificate"` // PEM
	PrivateKey  string `json:"privateKey"`  // PEM, PKCS #8
}

// NewAuthority makes a CA that is valid from an hour before now.
func NewAuthority(now time.Time, random io.Reader) (*Authority, error) {
	key, err := rsa.GenerateKey(random, rsaKeyBits)
	if err != nil {
		return nil, fmt.Errorf("generate CA key: %w", err)
	}

	serial, err := newSerial(random)
	if err != nil {
		return nil, err
	}

	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "cloudemu-k8s-ca"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(caValidYears, 0, 0),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
	}

	der, err := x509.CreateCertificate(random, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, fmt.Errorf("create CA certificate: %w", err)
	}

	return newAuthority(der, key, random)
}

func newAuthority(der []byte, key *rsa.PrivateKey, random io.Reader) (*Authority, error) {
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, fmt.Errorf("parse CA certificate: %w", err)
	}

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), random)
	if err != nil {
		return nil, fmt.Errorf("generate serving key: %w", err)
	}

	return &Authority{
		cert: cert, certPEM: pem.EncodeToMemory(&pem.Block{Type: pemCertificate, Bytes: der}), key: key, leafKey: leafKey,
	}, nil
}

// ParseAuthority reads an Authority written by MarshalJSON.
func ParseAuthority(data []byte, random io.Reader) (*Authority, error) {
	var saved authorityJSON
	if err := json.Unmarshal(data, &saved); err != nil {
		return nil, fmt.Errorf("%w: %w", errAuthority, err)
	}

	certBlock, _ := pem.Decode([]byte(saved.Certificate))
	keyBlock, _ := pem.Decode([]byte(saved.PrivateKey))

	if certBlock == nil || keyBlock == nil {
		return nil, fmt.Errorf("%w: the certificate or the private key is not PEM", errAuthority)
	}

	parsed, err := x509.ParsePKCS8PrivateKey(keyBlock.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errAuthority, err)
	}

	key, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("%w: the private key is a %T, want RSA", errAuthority, parsed)
	}

	a, err := newAuthority(certBlock.Bytes, key, random)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errAuthority, err)
	}

	if !a.cert.IsCA || !key.PublicKey.Equal(a.cert.PublicKey) {
		return nil, fmt.Errorf("%w: the private key does not belong to a CA certificate", errAuthority)
	}

	return a, nil
}

// MarshalJSON writes the certificate and the private key. The serving
// certificates are not saved: they are signed again on demand.
func (a *Authority) MarshalJSON() ([]byte, error) {
	key, err := x509.MarshalPKCS8PrivateKey(a.key)
	if err != nil {
		return nil, fmt.Errorf("marshal CA key: %w", err)
	}

	return json.Marshal(authorityJSON{
		Certificate: string(a.certPEM),
		PrivateKey:  string(pem.EncodeToMemory(&pem.Block{Type: pemPrivateKey, Bytes: key})),
	})
}

// CertPEM returns the CA certificate in PEM.
func (a *Authority) CertPEM() []byte { return slices.Clone(a.certPEM) }

// ServingCertificate signs a certificate for hosts and, when a client asks for
// another name (SNI), for serverName too. Signing takes about a millisecond, so
// nothing is cached: the client picks the name, and a cache would have to be
// bounded and to watch the expiry.
func (a *Authority) ServingCertificate(now time.Time, random io.Reader, hosts []string, serverName string) (*tls.Certificate, error) {
	names := slices.Clone(hosts)
	if serverName = strings.ToLower(serverName); serverName != "" && !slices.Contains(names, serverName) {
		names = append(names, serverName)
	}

	// Every certificate has its own serial: strict, non-Go verifiers reject two
	// different certificates under the same issuer and serial.
	serial, err := newSerial(random)
	if err != nil {
		return nil, err
	}

	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "cloudemu-k8s"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.AddDate(0, 0, leafValidDays),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		// Assert cA=FALSE explicitly so end-entity-strict verifiers accept the leaf.
		BasicConstraintsValid: true,
	}

	for _, n := range names {
		if ip := net.ParseIP(n); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)

			continue
		}

		tmpl.DNSNames = append(tmpl.DNSNames, n)
	}

	der, err := x509.CreateCertificate(random, tmpl, a.cert, &a.leafKey.PublicKey, a.key)
	if err != nil {
		return nil, fmt.Errorf("sign serving certificate: %w", err)
	}

	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, fmt.Errorf("parse serving certificate: %w", err)
	}

	return &tls.Certificate{Certificate: [][]byte{der, a.cert.Raw}, PrivateKey: a.leafKey, Leaf: leaf}, nil
}

func newSerial(random io.Reader) (*big.Int, error) {
	serial, err := rand.Int(random, new(big.Int).Lsh(big.NewInt(1), serialBits))
	if err != nil {
		return nil, fmt.Errorf("generate serial: %w", err)
	}

	return serial, nil
}

// TLSConfig is the TLS configuration of the Kubernetes data plane: get returns
// the certificate for the server name a client asks for ("" when it sends none).
func TLSConfig(get func(serverName string) (*tls.Certificate, error)) *tls.Config {
	cfg := &tls.Config{
		MinVersion:     tls.VersionTLS12,
		GetCertificate: func(h *tls.ClientHelloInfo) (*tls.Certificate, error) { return get(h.ServerName) },
		// Pin ALPN to HTTP/1.1. The data plane serves pods/exec and pods/attach by
		// hijacking the connection for a WebSocket upgrade (golang.org/x/net/websocket
		// calls http.Hijacker.Hijack with no fallback). Under an auto-negotiated
		// HTTP/2 connection that Hijack panics, so h2 must never be offered here.
		// Watch streaming is plain chunked HTTP/1.1, so it is unaffected.
		NextProtos: []string{"http/1.1"},
	}

	// httptest adds a certificate of its own to the configuration it is given,
	// and crypto/tls prefers that one for a client that sends no server name.
	served := cfg.Clone()
	cfg.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) { return served, nil }

	return cfg
}
