package resourcegroups_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	azrg "github.com/stackshy/cloudemu/v2/providers/azure/resourcegroups"
	"github.com/stackshy/cloudemu/v2/server/azure/resourcegroups"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// stubMember records its calls into a shared log.
type stubMember struct {
	name string
	err  error
	log  *[]string
}

func (*stubMember) Holds(context.Context, scope.Scope) (string, error) { return "", nil }

func (s *stubMember) Purge(_ context.Context, in scope.Scope) error {
	*s.log = append(*s.log, s.name+":"+in.ResourceGroup)

	return s.err
}

type phasedMember struct {
	stubMember
	phase int
}

func (p *phasedMember) PurgePhase() int { return p.phase }

// deleteGroup deletes the group g1 over the wire, with members registered, and
// returns the status.
func deleteGroup(t *testing.T, members ...scope.Member) int {
	t.Helper()

	store := azrg.New(nil)
	r := containers.NewRegistry(containers.Cascade)

	for _, m := range members {
		r.Register(m)
	}

	store.SetMembers(r)

	h := resourcegroups.NewWithStore(store, nil)

	put := httptest.NewRequest(http.MethodPut, "/subscriptions/s/resourceGroups/g1", strings.NewReader(`{"location":"eastus"}`))
	h.ServeHTTP(httptest.NewRecorder(), put)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/subscriptions/s/resourceGroups/g1", http.NoBody))

	return rec.Code
}

func TestSortPurgersOrdersByPhase(t *testing.T) {
	var log []string

	deleteGroup(t,
		&stubMember{name: "default-a", log: &log},
		&phasedMember{stubMember{name: "network", log: &log}, scope.PurgePhaseNetwork},
		&phasedMember{stubMember{name: "consumer", log: &log}, scope.PurgePhaseNetworkUsers},
		&phasedMember{stubMember{name: "compute", log: &log}, scope.PurgePhaseCompute},
		&stubMember{name: "default-b", log: &log},
	)

	want := "compute:g1,default-a:g1,default-b:g1,consumer:g1,network:g1"
	if got := strings.Join(log, ","); got != want {
		t.Errorf("purge order = %s, want %s", got, want)
	}
}

// TestCascadeContinuesPastFailingPurger pins that a member that fails neither
// fails the request nor stops the members after it.
func TestCascadeContinuesPastFailingPurger(t *testing.T) {
	var log []string

	code := deleteGroup(t,
		&stubMember{name: "broken", err: errors.New("cannot purge"), log: &log},
		&stubMember{name: "ok", log: &log},
	)
	if code != http.StatusAccepted {
		t.Fatalf("DELETE status = %d, want 202", code)
	}

	if got := strings.Join(log, ","); got != "broken:g1,ok:g1" {
		t.Errorf("members run = %s, want broken:g1,ok:g1", got)
	}
}
