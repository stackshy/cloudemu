package privateca

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	pcadriver "github.com/stackshy/cloudemu/v2/services/privateca/driver"
)

// TestConcurrentCAStateAndRevoke enables, disables, deletes and undeletes one
// CA and labels and revokes certificates from several goroutines, while others
// read them and scribble on what they got. A stored value is never written in
// place and a caller only gets copies, so the race detector must stay quiet and
// each certificate is revoked exactly once.
func TestConcurrentCAStateAndRevoke(t *testing.T) {
	const (
		workers, certs = 3, 30
		loc            = "us-central1"
	)

	m, ctx := newMock(t), context.Background()
	mustCreatePool(t, m, "pool")

	if _, _, err := m.CreateCertificateAuthority(ctx, &pcadriver.Config{
		Project: "p", Location: loc, CaPool: "pool", ID: "ca", Fields: rawFields(map[string]string{"type": "SELF_SIGNED"}),
	}); err != nil {
		t.Fatalf("CreateCertificateAuthority: %v", err)
	}

	for i := range certs {
		if _, err := m.CreateCertificate(ctx, &pcadriver.Config{Project: "p", Location: loc, CaPool: "pool", ID: fmt.Sprint(i)}); err != nil {
			t.Fatalf("CreateCertificate: %v", err)
		}
	}

	// done writes to a returned resource. A transition another worker made
	// first answers FailedPrecondition.
	done := func(op string, r *pcadriver.Resource, err error) bool {
		if err != nil {
			if !cerrors.IsFailedPrecondition(err) {
				t.Errorf("%s: %v", op, err)
			}

			return false
		}

		clear(r.Fields)

		return true
	}

	var (
		wg      sync.WaitGroup
		revoked atomic.Int64
	)

	for range workers {
		wg.Go(func() {
			for range certs {
				r, _, err := m.EnableCertificateAuthority(ctx, "p", loc, "pool", "ca")
				done("enable", r, err)
				r, _, err = m.DisableCertificateAuthority(ctx, "p", loc, "pool", "ca")
				done("disable", r, err)

				if _, err = m.DeleteCertificateAuthority(ctx, "p", loc, "pool", "ca"); err != nil && !cerrors.IsFailedPrecondition(err) {
					t.Errorf("delete: %v", err)
				}

				r, _, err = m.UndeleteCertificateAuthority(ctx, "p", loc, "pool", "ca")
				done("undelete", r, err)
			}
		})
		wg.Go(func() {
			for i := range certs {
				r, err := m.PatchCertificate(ctx, &pcadriver.Config{
					Project: "p", Location: loc, CaPool: "pool", ID: fmt.Sprint(i), Fields: rawFields(map[string]string{"labels": "kept"}),
				}, []string{"labels"})
				done("patch", r, err)

				r, err = m.RevokeCertificate(ctx, "p", loc, "pool", fmt.Sprint(i), "")
				if done("revoke", r, err) {
					revoked.Add(1)
				}
			}
		})
		wg.Go(func() {
			for i := range certs {
				r, err := m.GetCertificateAuthority(ctx, "p", loc, "pool", "ca")
				done("get CA", r, err)
				r, err = m.GetCertificate(ctx, "p", loc, "pool", fmt.Sprint(i))
				done("get certificate", r, err)
			}
		})
	}

	wg.Wait()

	if revoked.Load() != certs {
		t.Errorf("%d revocations succeeded, want one per certificate, %d", revoked.Load(), certs)
	}

	for i := range certs {
		r, err := m.GetCertificate(ctx, "p", loc, "pool", fmt.Sprint(i))
		if err != nil {
			t.Fatalf("GetCertificate: %v", err)
		}

		if len(r.Fields["revocationDetails"]) == 0 || len(r.Fields["pemCertificate"]) == 0 || caField(t, r, "labels") != "kept" {
			t.Fatalf("certificate %d lost a write: %v", i, r.Fields)
		}
	}

	ca, err := m.GetCertificateAuthority(ctx, "p", loc, "pool", "ca")
	if err != nil || len(ca.Fields["pemCaCertificates"]) == 0 || caField(t, ca, "state") == "" {
		t.Fatalf("CA = %+v, %v; want its state and certificates", ca, err)
	}
}
