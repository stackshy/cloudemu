package serverkit

import (
	"context"
	"crypto/ecdsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestTLSConfigSelfSigned checks the generated cert certifies localhost, the
// loopback IPs, the bind host, and any extra --tls-host SANs.
func TestTLSConfigSelfSigned(t *testing.T) {
	cfg := Config{Host: "myhost", TLSHosts: []string{"1.2.3.4", "extra.local"}}

	tc, err := tlsConfig(&cfg, "myhost:4568")
	if err != nil {
		t.Fatalf("tlsConfig: %v", err)
	}
	if len(tc.Certificates) != 1 {
		t.Fatalf("got %d certificates, want 1", len(tc.Certificates))
	}

	leaf, err := x509.ParseCertificate(tc.Certificates[0].Certificate[0])
	if err != nil {
		t.Fatalf("parse leaf: %v", err)
	}

	wantDNS := map[string]bool{"localhost": false, "myhost": false, "extra.local": false}
	for _, n := range leaf.DNSNames {
		if _, ok := wantDNS[n]; ok {
			wantDNS[n] = true
		}
	}
	for name, seen := range wantDNS {
		if !seen {
			t.Fatalf("cert DNS names %v missing %q", leaf.DNSNames, name)
		}
	}

	var haveLoopback, haveExtra bool
	for _, ip := range leaf.IPAddresses {
		if ip.String() == "127.0.0.1" {
			haveLoopback = true
		}
		if ip.String() == "1.2.3.4" {
			haveExtra = true
		}
	}
	if !haveLoopback {
		t.Fatalf("cert IPs %v missing loopback 127.0.0.1", leaf.IPAddresses)
	}
	if !haveExtra {
		t.Fatalf("cert IPs %v missing extra SAN 1.2.3.4", leaf.IPAddresses)
	}
}

// TestTLSConfigCustomCert checks a user-supplied --tls-cert/--tls-key pair is
// loaded instead of minting a self-signed cert.
func TestTLSConfigCustomCert(t *testing.T) {
	dir := t.TempDir()
	certPath := filepath.Join(dir, "cert.pem")
	keyPath := filepath.Join(dir, "key.pem")

	cert, err := selfSignedCert([]string{"localhost"})
	if err != nil {
		t.Fatalf("mint cert for fixture: %v", err)
	}
	writePEM(t, certPath, "CERTIFICATE", cert.Certificate[0])
	keyDER, err := x509.MarshalECPrivateKey(cert.PrivateKey.(*ecdsa.PrivateKey)) //nolint:forcetypeassert // selfSignedCert uses ECDSA
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	writePEM(t, keyPath, "EC PRIVATE KEY", keyDER)

	cfg := Config{TLSCert: certPath, TLSKey: keyPath}
	tc, err := tlsConfig(&cfg, "127.0.0.1:4568")
	if err != nil {
		t.Fatalf("tlsConfig with custom cert: %v", err)
	}
	if len(tc.Certificates) != 1 {
		t.Fatalf("got %d certificates, want 1", len(tc.Certificates))
	}
}

func writePEM(t *testing.T, path, blockType string, der []byte) {
	t.Helper()
	b := pem.EncodeToMemory(&pem.Block{Type: blockType, Bytes: der})
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// TestAzureCertFileTrustsTheListener: with AzureCertFile set, serve writes the
// certificate its Azure listener presents before the endpoints file, and a
// client that trusts only that file reaches the listener, with the generated
// certificate and with a --tls-cert one.
func TestAzureCertFileTrustsTheListener(t *testing.T) {
	custom := t.TempDir()
	certPath, keyPath := filepath.Join(custom, "cert.pem"), filepath.Join(custom, "key.pem")

	cert, err := selfSignedCert([]string{"localhost"})
	if err != nil {
		t.Fatal(err)
	}

	writePEM(t, certPath, "CERTIFICATE", cert.Certificate[0])

	keyDER, err := x509.MarshalECPrivateKey(cert.PrivateKey.(*ecdsa.PrivateKey)) //nolint:forcetypeassert // selfSignedCert uses ECDSA
	if err != nil {
		t.Fatal(err)
	}

	writePEM(t, keyPath, "EC PRIVATE KEY", keyDER)

	for name, pair := range map[string][2]string{"generated": {}, "tls-cert": {certPath, keyPath}} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			certFile, endpoints := filepath.Join(dir, "azure-cert.pem"), filepath.Join(dir, "endpoints.json")

			app := newTestApp(t, Config{
				Providers: []string{"azure"}, Host: "127.0.0.1", Ports: map[string]string{"azure": servetest.Port(t)},
				Admin: true, TLSCert: pair[0], TLSKey: pair[1], AzureCertFile: certFile, EndpointsFile: endpoints,
			})

			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)

			go func() { done <- app.Serve(ctx) }()

			t.Cleanup(func() {
				cancel()
				<-done
			})

			eps := waitEndpointsFile(t, endpoints)

			ca, err := os.ReadFile(certFile)
			if err != nil {
				t.Fatalf("the endpoints file is there but the certificate file is not: %v", err)
			}

			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM(ca) {
				t.Fatalf("%s holds no PEM certificate", certFile)
			}

			hc := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}}}

			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, eps["azure"]+"/_cloudemu/health", http.NoBody)
			if err != nil {
				t.Fatal(err)
			}

			resp, err := hc.Do(req)
			if err != nil {
				t.Fatalf("health over the Azure listener, trusting only %s: %v", certFile, err)
			}

			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()

			if resp.StatusCode != http.StatusOK {
				t.Fatalf("health = %d, want 200", resp.StatusCode)
			}
		})
	}
}

// waitEndpointsFile waits for serve's endpoints file and returns it.
func waitEndpointsFile(t *testing.T, path string) map[string]string {
	t.Helper()

	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}

		var eps map[string]string
		if err := json.Unmarshal(b, &eps); err == nil && eps["azure"] != "" {
			return eps
		}
	}

	t.Fatalf("no endpoints file at %s", path)

	return nil
}
