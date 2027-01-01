package subscriptions

import (
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/subscriptions/driver"
)

func ids(t *testing.T, m *Mock) []string {
	t.Helper()

	subs, err := m.ListSubscriptions(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	out := make([]string, 0, len(subs))
	for _, s := range subs {
		out = append(out, s.ID)
	}

	return out
}

func newMock(own string, others ...string) *Mock {
	return New(config.NewOptions(config.WithAccountID(own), config.WithAzureSubscriptions(others...)))
}

// The provider's own id and every configured one exist from the start, the own
// one first and none twice.
func TestDefaultIDsPreCreated(t *testing.T) {
	if got, own := ids(t, New(config.NewOptions())), config.NewOptions().AccountID; !slices.Equal(got, []string{own}) {
		t.Errorf("default subscriptions = %v, want [%s]", got, own)
	}

	m := newMock("sub-z", "sub-b", "SUB-Z", "sub-a")

	if got, want := ids(t, m), []string{"sub-z", "sub-b", "sub-a"}; !slices.Equal(got, want) {
		t.Errorf("subscriptions = %v, want %v", got, want)
	}

	s, err := m.GetSubscription(t.Context(), "SUB-A")
	if err != nil {
		t.Fatal(err)
	}

	if want := enabled("sub-a"); !reflect.DeepEqual(*s, want) {
		t.Errorf("GetSubscription = %+v, want %+v", *s, want)
	}
}

func TestUnknownSubscription(t *testing.T) {
	m := newMock("own")

	if _, err := m.GetSubscription(t.Context(), "nope"); !cerrors.IsNotFound(err) || cerrors.ReasonOf(err) != driver.ReasonNotFound {
		t.Errorf("GetSubscription = %v, want NotFound with %s", err, driver.ReasonNotFound)
	}

	if _, ok := m.State(t.Context(), scope.Scope{Subscription: "nope"}); ok {
		t.Error("State reports an unknown subscription as existing")
	}

	if st, ok := m.State(t.Context(), scope.Scope{Subscription: "OWN"}); !ok || st != scope.StateActive {
		t.Errorf("State of the own subscription = %s, %v", st, ok)
	}
}

func TestCreateSubscription(t *testing.T) {
	m := newMock("own")

	if s, err := m.CreateSubscription(t.Context(), "New"); err != nil || s.ID != "New" || s.State != driver.StateEnabled {
		t.Fatalf("CreateSubscription = %+v, %v", s, err)
	}

	if _, err := m.CreateSubscription(t.Context(), "new"); !cerrors.IsAlreadyExists(err) {
		t.Errorf("second create = %v, want AlreadyExists", err)
	}

	for _, id := range []string{"", "a/b"} {
		if _, err := m.CreateSubscription(t.Context(), id); !cerrors.IsInvalidArgument(err) {
			t.Errorf("create %q = %v, want InvalidArgument", id, err)
		}
	}
}

func TestListTenants(t *testing.T) {
	got, err := newMock("own").ListTenants(t.Context())
	if err != nil || len(got) != 1 || got[0].ID != TenantID {
		t.Errorf("ListTenants = %+v, %v", got, err)
	}
}

// A restore brings back seeded subscriptions, drops the ones made since, and
// keeps the ones this process was configured with.
func TestRestoreKeepsConfigured(t *testing.T) {
	src := newMock("old-own")
	if _, err := src.CreateSubscription(t.Context(), "seeded"); err != nil {
		t.Fatal(err)
	}

	seg, err := snapshottest.Take(t.Context(), src, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	dst := newMock("own", "second")
	if _, err := dst.CreateSubscription(t.Context(), "later"); err != nil {
		t.Fatal(err)
	}

	if err := dst.Restore(t.Context(), seg); err != nil {
		t.Fatal(err)
	}

	if got, want := ids(t, dst), []string{"own", "second", "old-own", "seeded"}; !slices.Equal(got, want) {
		t.Errorf("subscriptions after the restore = %v, want %v", got, want)
	}

	if err := dst.Restore(t.Context(), snapshot.Segment{}); err != nil || len(ids(t, dst)) != 4 {
		t.Errorf("restore of a snapshot without subscriptions: %v, %v", ids(t, dst), err)
	}
}

func TestConcurrentCreate(t *testing.T) {
	m := newMock("own")

	var (
		wg      sync.WaitGroup
		created = make(chan struct{}, 20)
	)

	for range cap(created) {
		wg.Go(func() {
			if _, err := m.CreateSubscription(t.Context(), "same"); err == nil {
				created <- struct{}{}
			}

			_, _ = m.ListSubscriptions(t.Context())
			_, _ = m.State(t.Context(), scope.Scope{Subscription: "same"})
		})
	}

	wg.Wait()

	if len(created) != 1 {
		t.Errorf("%d creates of one id succeeded, want 1", len(created))
	}
}
