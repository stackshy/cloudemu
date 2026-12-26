//go:build unix

package servetest

import (
	"context"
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
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

const (
	certValidity       = 24 * time.Hour
	keyFileMode        = 0o600
	serialBits         = 62
	databricksShards   = 100 // adb-<id>.<shard>.azuredatabricks.net, shard 0-99 (providers/azure/databricks)
	presentedCATimeout = 10 * time.Second
	fixedHosts         = 6
	pemCertificate     = "CERTIFICATE"
)

// ErrNoCertificate means a TLS listener presented no certificate.
var ErrNoCertificate = errors.New("servetest: listener presented no certificate")

// azureCertHosts are the SANs of the harness Azure certificate. A wildcard
// covers one label only, so the Databricks workspace hosts
// (adb-<id>.<shard>.azuredatabricks.net) and Kusto cluster hosts
// (<cluster>.<region>.kusto.windows.net) need one wildcard per shard and region.
// azurerm dials a new Key Vault's https://<vault>.vault.azure.net/ itself, and
// azurerm and az dial a storage account's table host.
func azureCertHosts() []string {
	regions := kustoRegions()
	hosts := make([]string, 0, fixedHosts+databricksShards+len(regions))
	hosts = append(hosts, "localhost", "host.docker.internal", "*.azuredatabricks.net", "*.kusto.windows.net",
		"*.vault.azure.net", "*.table.core.windows.net")

	for shard := range databricksShards {
		hosts = append(hosts, "*."+strconv.Itoa(shard)+".azuredatabricks.net")
	}

	for _, region := range regions {
		hosts = append(hosts, "*."+region+".kusto.windows.net")
	}

	return hosts
}

// kustoRegions are the regions the harness certificate covers for Kusto hosts.
func kustoRegions() []string {
	return []string{
		"australiaeast", "brazilsouth", "canadacentral", "centralindia", "centralus", "eastasia", "eastus", "eastus2",
		"francecentral", "germanywestcentral", "japaneast", "japanwest", "koreacentral", "northcentralus", "northeurope",
		"norwayeast", "southafricanorth", "southcentralus", "southeastasia", "swedencentral", "switzerlandnorth",
		"uaenorth", "uksouth", "ukwest", "westcentralus", "westeurope", "westus", "westus2", "westus3",
	}
}

// writeAzureCert writes a self-signed certificate for the Azure listener
// unless the instance uses serve's own default certificate.
func (i *Instance) writeAzureCert() {
	if !i.wants(Azure) || i.cfg.defaultTLS {
		return
	}

	certPEM, keyPEM, err := selfSignedCert(azureCertHosts())
	if err != nil {
		i.tb.Fatalf("servetest: Azure certificate: %v", err)
	}

	dir := filepath.Dir(i.Home)
	i.certFile = filepath.Join(dir, "azure-cert.pem")
	i.keyFile = filepath.Join(dir, "azure-key.pem")

	// The image user of a WithVolume container is not the file's owner.
	certMode := os.FileMode(keyFileMode)
	if i.docker != nil {
		certMode = sharedFileMode
	}

	if err := os.WriteFile(i.certFile, certPEM, certMode); err != nil {
		i.tb.Fatalf("servetest: %v", err)
	}

	// The image user of a WithVolume container is not the file's owner.
	keyMode := os.FileMode(keyFileMode)
	if i.docker != nil {
		keyMode = sharedFileMode
	}

	if err := os.WriteFile(i.keyFile, keyPEM, keyMode); err != nil {
		i.tb.Fatalf("servetest: %v", err)
	}

	i.AzureCA = string(certPEM)
}

// AzureCertFiles are the harness certificate and key the Azure listener
// serves, for a row that starts its own daemon with them; both are "" with
// WithDefaultTLS or without Azure. The certificate names 127.0.0.1 and
// localhost, not 0.0.0.0.
func (i *Instance) AzureCertFiles() (cert, key string) { return i.certFile, i.keyFile }

// selfSignedCert returns a CA certificate that is also the serving certificate
// for 127.0.0.1 and hosts.
func selfSignedCert(hosts []string) (certPEM, keyPEM []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}

	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), serialBits))
	if err != nil {
		return nil, nil, err
	}

	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "cloudemu servetest"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(certValidity),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		IPAddresses:           []net.IP{net.ParseIP(serveHost)},
		DNSNames:              hosts,
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}

	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, err
	}

	return pem.EncodeToMemory(&pem.Block{Type: pemCertificate, Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), nil
}

// presentedCA returns, as PEM, the last certificate of the chain the TLS
// listener at rawURL presents: the issuer a client then trusts. Verification
// stays on: an untrusted chain fails the handshake, and the chain is read from
// that error. Callers verify every later connection against the result.
func presentedCA(ctx context.Context, rawURL string) ([]byte, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(ctx, presentedCATimeout)
	defer cancel()

	d := tls.Dialer{Config: &tls.Config{MinVersion: tls.VersionTLS12, ServerName: u.Hostname()}}

	var (
		certs   []*x509.Certificate
		untrust *tls.CertificateVerificationError
	)

	conn, err := d.DialContext(ctx, "tcp", u.Host)

	switch {
	case errors.As(err, &untrust):
		certs = untrust.UnverifiedCertificates
	case err != nil:
		return nil, fmt.Errorf("read presented certificate: %w", err)
	default:
		defer conn.Close()

		tlsConn, ok := conn.(*tls.Conn)
		if !ok {
			return nil, ErrNoCertificate
		}

		certs = tlsConn.ConnectionState().PeerCertificates
	}

	if len(certs) == 0 {
		return nil, ErrNoCertificate
	}

	return pem.EncodeToMemory(&pem.Block{Type: pemCertificate, Bytes: certs[len(certs)-1].Raw}), nil
}

// K8sPresentedCA returns the issuer of the chain the Kubernetes listener
// presents. Call it again after every restart: the serving CA changes on each
// start until A12 is fixed.
func (i *Instance) K8sPresentedCA(ctx context.Context) ([]byte, error) {
	return presentedCA(ctx, i.URL[K8s])
}

// HTTPClient returns the client for the instance's listeners. It trusts
// AzureCA for the HTTPS Azure listener and is rebuilt on every start, since
// serve's default certificate changes on each start.
func (i *Instance) HTTPClient() *http.Client { return i.hc }

func (i *Instance) newHTTPClient() {
	if i.hc != nil {
		i.hc.CloseIdleConnections()
	}

	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM([]byte(i.AzureCA))

	i.hc = &http.Client{Transport: &http.Transport{
		Proxy:           nil,
		TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
	}}
}
