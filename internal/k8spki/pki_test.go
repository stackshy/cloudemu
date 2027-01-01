package k8spki

import (
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func testAuthority(t *testing.T, now time.Time) *Authority {
	t.Helper()

	a, err := NewAuthority(now, rand.Reader)
	if err != nil {
		t.Fatalf("NewAuthority: %v", err)
	}

	return a
}

// TestServingTLSConfig_PinsHTTP11 asserts the k8s data-plane serving config
// offers only http/1.1 via ALPN. This is load-bearing: pods/exec and pods/attach
// hijack the connection for a WebSocket upgrade (golang.org/x/net/websocket calls
// http.Hijacker.Hijack with no fallback), which PANICS under an HTTP/2 connection.
// http/1.1 must be first (and h2 absent) so the listener never negotiates h2.
func TestServingTLSConfig_PinsHTTP11(t *testing.T) {
	ca := testAuthority(t, time.Now())
	cfg := TLSConfig(func(name string) (*tls.Certificate, error) {
		return ca.ServingCertificate(time.Now(), rand.Reader, []string{"127.0.0.1"}, name)
	})

	if len(cfg.NextProtos) == 0 || cfg.NextProtos[0] != "http/1.1" {
		t.Fatalf("NextProtos = %v, want http/1.1 first", cfg.NextProtos)
	}

	for _, p := range cfg.NextProtos {
		if p == "h2" {
			t.Fatalf("NextProtos %v must not offer h2 (Hijack panics under h2)", cfg.NextProtos)
		}
	}
}

// TestServingTLSConfig_NegotiatesHTTP11UnderH2Offer is the panic-path proof: a
// client offering h2 first in ALPN must still negotiate http/1.1 against the k8s
// listener, so the WebSocket hijack path is never reached over an h2 connection.
func TestServingTLSConfig_NegotiatesHTTP11UnderH2Offer(t *testing.T) {
	ca := testAuthority(t, time.Now())
	cfg := TLSConfig(func(name string) (*tls.Certificate, error) {
		return ca.ServingCertificate(time.Now(), rand.Reader, []string{"127.0.0.1"}, name)
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	srv := &http.Server{
		Handler:           http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }),
		TLSConfig:         cfg,
		ReadHeaderTimeout: 5 * time.Second,
	}
	// ServeTLS is where net/http would auto-enable h2 for a listener whose
	// TLSConfig does not pin NextProtos; running it exercises that path.
	go func() { _ = srv.ServeTLS(ln, "", "") }()
	defer srv.Close()

	conn, err := tls.Dial("tcp", ln.Addr().String(), &tls.Config{
		InsecureSkipVerify: true, //nolint:gosec // test dial; we only inspect the negotiated ALPN.
		NextProtos:         []string{"h2", "http/1.1"},
	})
	if err != nil {
		t.Fatalf("tls dial: %v", err)
	}
	defer conn.Close()

	if got := conn.ConnectionState().NegotiatedProtocol; got != "http/1.1" {
		t.Fatalf("negotiated ALPN = %q, want http/1.1 (h2 would panic the WebSocket hijack)", got)
	}
}

// TestLeafVerifiesAgainstCA: a client that trusts only the CA verifies the
// serving certificate for the configured hosts and for the name it asks for.
func TestLeafVerifiesAgainstCA(t *testing.T) {
	now := time.Date(2031, 2, 3, 4, 5, 6, 0, time.UTC)
	a := testAuthority(t, now)
	roots := x509.NewCertPool()

	if !roots.AppendCertsFromPEM(a.CertPEM()) {
		t.Fatal("CertPEM is not a PEM certificate")
	}

	c, err := a.ServingCertificate(now, rand.Reader, []string{"127.0.0.1", "localhost"}, "Emulator.Internal")
	if err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"127.0.0.1", "localhost", "emulator.internal"} {
		if _, err := c.Leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: name, CurrentTime: now}); err != nil {
			t.Errorf("verify for %s: %v", name, err)
		}
	}

	if _, err := c.Leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: "other.internal", CurrentTime: now}); err == nil {
		t.Error("the certificate verifies for a name nobody asked for")
	}

	if _, err := c.Leaf.Verify(x509.VerifyOptions{Roots: x509.NewCertPool(), CurrentTime: now}); err == nil {
		t.Error("the certificate verifies against an empty root pool")
	}
}

// TestTimesComeFromTheCaller: both validity windows start at the caller's
// time, and a serving certificate signed later is valid then.
func TestTimesComeFromTheCaller(t *testing.T) {
	now := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	a := testAuthority(t, now)

	if want := now.Add(-time.Hour); !a.cert.NotBefore.Equal(want) || !a.cert.NotAfter.Equal(now.AddDate(caValidYears, 0, 0)) {
		t.Errorf("CA valid %s to %s, want from %s for %d years", a.cert.NotBefore, a.cert.NotAfter, want, caValidYears)
	}

	serials := map[string]bool{}

	for _, at := range []time.Time{now, now.AddDate(0, 0, leafValidDays+1)} {
		c, err := a.ServingCertificate(at, rand.Reader, []string{"localhost"}, "")
		if err != nil {
			t.Fatal(err)
		}

		if !c.Leaf.NotBefore.Equal(at.Add(-time.Hour)) || !c.Leaf.NotAfter.Equal(at.AddDate(0, 0, leafValidDays)) {
			t.Errorf("signed at %s: valid %s to %s", at, c.Leaf.NotBefore, c.Leaf.NotAfter)
		}

		serials[c.Leaf.SerialNumber.String()] = true
	}

	if len(serials) != 2 {
		t.Error("two serving certificates share a serial")
	}
}

// TestAuthorityJSONRoundTrip: the parsed authority has the same certificate
// and signs certificates the original one verifies.
func TestAuthorityJSONRoundTrip(t *testing.T) {
	now := time.Now()
	a := testAuthority(t, now)

	raw, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}

	b, err := ParseAuthority(raw, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(a.CertPEM(), b.CertPEM()) {
		t.Fatal("the CA certificate changed in the round trip")
	}

	c, err := b.ServingCertificate(now, rand.Reader, []string{"localhost"}, "")
	if err != nil {
		t.Fatal(err)
	}

	if err := c.Leaf.CheckSignatureFrom(a.cert); err != nil {
		t.Errorf("a certificate of the parsed CA does not verify against the original: %v", err)
	}
}

func TestParseAuthorityRejectsBadInput(t *testing.T) {
	now := time.Now()

	saved := func(a *Authority) authorityJSON {
		raw, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}

		var out authorityJSON
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}

		return out
	}

	one, two := saved(testAuthority(t, now)), saved(testAuthority(t, now))

	for name, in := range map[string]authorityJSON{
		"empty":           {},
		"no key":          {Certificate: one.Certificate},
		"key of another":  {Certificate: one.Certificate, PrivateKey: two.PrivateKey},
		"swapped":         {Certificate: one.PrivateKey, PrivateKey: one.Certificate},
		"truncated bytes": {Certificate: strings.Replace(one.Certificate, "MII", "MIA", 1), PrivateKey: one.PrivateKey},
	} {
		t.Run(name, func(t *testing.T) {
			raw, err := json.Marshal(in)
			if err != nil {
				t.Fatal(err)
			}

			if _, err := ParseAuthority(raw, rand.Reader); err == nil {
				t.Error("ParseAuthority accepted it")
			}
		})
	}

	if _, err := ParseAuthority([]byte("["), rand.Reader); err == nil {
		t.Error("ParseAuthority accepted broken JSON")
	}
}
