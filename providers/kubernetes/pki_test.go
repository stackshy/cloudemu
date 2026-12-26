package kubernetes_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
)

func pkiState(t *testing.T, p *kubernetes.PKI) snapshot.Segment {
	t.Helper()

	frozen, err := p.Snapshot(t.Context(), snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	seg, err := snapshot.Encode(t.Context(), frozen, snapshot.BodyTable{})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}

	return seg
}

// TestPKIRestoreServesTheSavedCA: after a Restore a running listener serves
// the saved CA at once, and a client that trusted the replaced one fails.
func TestPKIRestoreServesTheSavedCA(t *testing.T) {
	saved, running := kubernetes.NewPKI(), kubernetes.NewPKI()

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") }))
	srv.TLS = running.ServingTLSConfig([]string{"127.0.0.1"})
	srv.StartTLS()
	defer srv.Close()

	get := func(ca []byte) error {
		roots := x509.NewCertPool()
		roots.AppendCertsFromPEM(ca)

		hc := &http.Client{Transport: &http.Transport{
			DisableKeepAlives: true, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots},
		}}

		resp, err := hc.Get(srv.URL)
		if err != nil {
			return err
		}

		return resp.Body.Close()
	}

	replaced := running.CertPEM()
	if err := get(replaced); err != nil {
		t.Fatalf("before the restore: %v", err)
	}

	if err := running.Restore(context.Background(), pkiState(t, saved)); err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(running.CertPEM(), saved.CertPEM()) {
		t.Error("the restored PKI advertises another CA")
	}

	if err := get(saved.CertPEM()); err != nil {
		t.Errorf("after the restore, trusting the saved CA: %v", err)
	}

	if err := get(replaced); err == nil {
		t.Error("after the restore the listener still serves the replaced CA")
	}
}

// TestPKISnapshotFixesTheCA: the first snapshot makes the CA, so the state
// saved before any client asked for it holds the CA clients get later.
func TestPKISnapshotFixesTheCA(t *testing.T) {
	p := kubernetes.NewPKI()
	first := pkiState(t, p)

	if !bytes.Equal(first.State, pkiState(t, p).State) {
		t.Error("two snapshots of an unchanged PKI differ")
	}

	other := kubernetes.NewPKI()
	if err := other.Restore(t.Context(), first); err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(other.CertPEM(), p.CertPEM()) {
		t.Error("the CA after the snapshot is not the saved one")
	}
}

func TestPKIRestoreRejectsBrokenState(t *testing.T) {
	p := kubernetes.NewPKI()
	before := p.CertPEM()

	if err := p.Restore(t.Context(), snapshot.Segment{State: []byte("{}")}); err == nil {
		t.Error("Restore accepted a CA without a certificate")
	}

	if !bytes.Equal(before, p.CertPEM()) {
		t.Error("a failed restore replaced the CA")
	}
}

func TestPKIReadsTheClock(t *testing.T) {
	now := time.Date(2035, 6, 7, 8, 9, 10, 0, time.UTC)

	c, err := kubernetes.NewPKI(config.WithClock(config.NewFakeClock(now))).ServingCertificate([]string{"localhost"}, "")
	if err != nil {
		t.Fatal(err)
	}

	if want := now.Add(-time.Hour); !c.Leaf.NotBefore.Equal(want) {
		t.Errorf("serving certificate valid from %s, want %s", c.Leaf.NotBefore, want)
	}
}

// TestTargetsWithoutDataPlane: with the data plane off the CA is still saved.
func TestTargetsWithoutDataPlane(t *testing.T) {
	for dataPlane, want := range map[bool][]string{false: {"pki"}, true: {"dataplane", "pki"}} {
		got, err := kubernetes.NewTargets(dataPlane).Services()
		if err != nil {
			t.Fatal(err)
		}

		if keys := slices.Sorted(maps.Keys(got)); !slices.Equal(keys, want) {
			t.Errorf("data plane %t: services %v, want %v", dataPlane, keys, want)
		}
	}
}

// TestPKIConcurrentUse: handshakes and reads during a restore all see one
// whole CA (run with -race).
func TestPKIConcurrentUse(t *testing.T) {
	p, saved := kubernetes.NewPKI(), kubernetes.NewPKI()
	seg := pkiState(t, saved)

	var wg sync.WaitGroup

	for range 8 {
		wg.Go(func() {
			if len(p.CertPEM()) == 0 {
				t.Error("no CA")
			}

			if _, err := p.ServingCertificate([]string{"localhost"}, "emulator.internal"); err != nil {
				t.Error(err)
			}
		})
	}

	wg.Go(func() {
		if err := p.Restore(context.Background(), seg); err != nil {
			t.Error(err)
		}
	})
	wg.Wait()

	if !bytes.Equal(p.CertPEM(), saved.CertPEM()) {
		t.Error("the restored CA is not the one in use")
	}
}

func TestEnsureClusterCA(t *testing.T) {
	kubernetes.EnsureClusterCA(nil)

	own := config.NewOptions()
	kubernetes.EnsureClusterCA(own)

	first := own.ClusterCAData()
	if first == "" {
		t.Fatal("options without a CA did not get one")
	}

	kubernetes.EnsureClusterCA(own)

	if own.ClusterCAData() != first {
		t.Error("the second service of a provider replaced the CA")
	}

	pki := kubernetes.NewPKI()
	given := config.NewOptions(config.WithClusterCA(pki))
	kubernetes.EnsureClusterCA(given)

	if given.ClusterCA != config.ClusterCA(pki) {
		t.Error("the CA from WithClusterCA was replaced")
	}
}
