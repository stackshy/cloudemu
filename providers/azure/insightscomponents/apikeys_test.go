package insightscomponents

import (
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

const componentID = "/subscriptions/s/resourceGroups/r/providers/Microsoft.Insights/components/c"

func newTestMock() *Mock {
	return New(config.NewFakeClock(time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)))
}

func newKey(id string) *APIKey {
	return &APIKey{Name: "k" + id, LinkedReadProperties: []string{componentID + "/api"}}
}

func TestAPIKeyValidationAndLifecycle(t *testing.T) {
	m := newTestMock()

	if _, err := m.CreateAPIKey("s", "r", "c", componentID, newKey("1")); !cerrors.IsNotFound(err) {
		t.Fatalf("missing component: %v", err)
	}

	m.Set(&Component{Subscription: "s", ResourceGroup: "r", Name: "c"})

	bad := []*APIKey{
		{Name: " ", LinkedReadProperties: []string{componentID + "/api"}},
		{Name: "k"},
		{Name: "k", LinkedWriteProperties: []string{"/subscriptions/other/api"}},
	}

	for _, k := range bad {
		if _, err := m.CreateAPIKey("s", "r", "c", componentID, k); !cerrors.IsInvalidArgument(err) {
			t.Fatalf("key %+v: %v", k, err)
		}
	}

	got, err := m.CreateAPIKey("s", "r", "c", componentID, newKey("1"))
	if err != nil || len(got.Key) != 2*apiKeyBytes {
		t.Fatalf("create: %v %+v", err, got)
	}

	if k, ok := m.APIKeyByID("s", "r", "c", got.ID); !ok || k.Name != "k1" {
		t.Fatalf("get: %v %v", k, ok)
	}

	if _, ok := m.APIKeyByID("s", "r", "nope", got.ID); ok {
		t.Fatal("key found on a missing component")
	}

	if k, ok := m.DeleteAPIKey("s", "r", "c", got.ID); !ok || k.Name != "k1" {
		t.Fatalf("delete: %v %v", k, ok)
	}

	if _, ok := m.DeleteAPIKey("s", "r", "c", got.ID); ok {
		t.Fatal("second delete succeeded")
	}

	if _, ok := m.APIKeyByID("s", "r", "c", got.ID); ok {
		t.Fatal("deleted key still readable")
	}
}

func TestAPIKeyLimitUnderConcurrency(t *testing.T) {
	m := newTestMock()
	m.Set(&Component{Subscription: "s", ResourceGroup: "r", Name: "c"})

	var (
		wg sync.WaitGroup
		mu sync.Mutex
		ok int
	)

	for i := range 25 {
		wg.Add(1)

		go func() {
			defer wg.Done()

			if _, err := m.CreateAPIKey("s", "r", "c", componentID, newKey(strconv.Itoa(i))); err == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		}()
	}

	wg.Wait()

	c, _ := m.Get("s", "r", "c")
	if ok != maxAPIKeys || len(c.APIKeys) != maxAPIKeys {
		t.Fatalf("accepted %d, stored %d, want %d", ok, len(c.APIKeys), maxAPIKeys)
	}
}

func TestCreateTimeUsesClock(t *testing.T) {
	m := newTestMock()

	c := &Component{Subscription: "s", ResourceGroup: "r", Name: "c"}
	m.Set(c)

	if c.CreationDate != "2025-01-02T03:04:05+00:00" {
		t.Fatalf("CreationDate = %q", c.CreationDate)
	}

	// A replace keeps the stored create time.
	m.Set(&Component{Subscription: "s", ResourceGroup: "r", Name: "c", CreationDate: "2020-01-01T00:00:00+00:00"})

	if got, _ := m.Get("s", "r", "c"); got.CreationDate != "2020-01-01T00:00:00+00:00" {
		t.Fatalf("replaced CreationDate = %q", got.CreationDate)
	}

	k1, err := m.CreateAPIKey("s", "r", "c", componentID, newKey("1"))
	if err != nil {
		t.Fatal(err)
	}

	k2, err := m.CreateAPIKey("s", "r", "c", componentID, newKey("1"))
	if err != nil {
		t.Fatal(err)
	}

	if k1.CreatedDate != "2025-01-02T03:04:05+00:00" || k1.ID == k2.ID {
		t.Fatalf("keys: %q %q / %q", k1.CreatedDate, k1.ID, k2.ID)
	}
}
