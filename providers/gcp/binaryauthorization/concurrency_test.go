package binaryauthorization_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stackshy/cloudemu/v2/providers/gcp/resourceiam"
	"github.com/stackshy/cloudemu/v2/services/binaryauthorization/driver"
)

// TestConcurrentSetIamPolicy adds members to one attestor's policy from
// several goroutines, each with a read-modify-write on the etag, while another
// reads it and scribbles on what it got. A stored value is never written in
// place and a caller only gets copies, so the race detector must stay quiet and
// every write that was not aborted is in the policy.
func TestConcurrentSetIamPolicy(t *testing.T) {
	const writes = 50

	m, ctx := newMock(), context.Background()

	a, err := m.CreateAttestor(ctx, project, "race", driver.AttestorConfig{
		UserOwnedGrafeasNote: &driver.UserOwnedGrafeasNote{NoteReference: "n"},
	})
	if err != nil {
		t.Fatalf("CreateAttestor: %v", err)
	}

	// add appends one binding and reports false when another writer was first.
	add := func() bool {
		p, err := m.GetIamPolicy(ctx, a.Name)
		if err != nil {
			t.Errorf("GetIamPolicy: %v", err)
			return false
		}

		p.Bindings = append(p.Bindings, driver.IAMBinding{Role: "roles/viewer", Members: []string{"user:x@y.com"}})

		_, err = m.SetIamPolicy(ctx, a.Name, *p)
		if err != nil && !errors.Is(err, resourceiam.ErrAborted) {
			t.Errorf("SetIamPolicy: %v", err)
		}

		return err == nil
	}

	var (
		wg   sync.WaitGroup
		sets atomic.Int64
	)

	for range 3 {
		wg.Go(func() {
			for range writes {
				if add() {
					sets.Add(1)
				}
			}
		})
	}

	wg.Go(func() {
		for range writes {
			p, err := m.GetIamPolicy(ctx, a.Name)
			if err != nil {
				t.Errorf("GetIamPolicy: %v", err)
				return
			}

			for i := range p.Bindings {
				p.Bindings[i].Members[0] = "scribble"
			}
		}
	})

	wg.Wait()

	p, err := m.GetIamPolicy(ctx, a.Name)
	if err != nil {
		t.Fatalf("GetIamPolicy: %v", err)
	}

	if len(p.Bindings) == 0 || int64(len(p.Bindings)) != sets.Load() {
		t.Fatalf("bindings = %d, want one per accepted set, %d", len(p.Bindings), sets.Load())
	}

	for _, b := range p.Bindings {
		if b.Members[0] != "user:x@y.com" {
			t.Fatalf("a reader changed the stored policy: %+v", b)
		}
	}
}
