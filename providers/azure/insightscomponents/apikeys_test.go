package insightscomponents

import (
	"strconv"
	"sync"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

const componentID = "/subscriptions/s/resourceGroups/r/providers/Microsoft.Insights/components/c"

func newKey(id string) *APIKey {
	return &APIKey{ID: componentID + "/apikeys/" + id, Name: "k" + id, LinkedReadProperties: []string{componentID + "/api"}}
}

func TestAPIKeyValidationAndLifecycle(t *testing.T) {
	m := New()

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
	m := New()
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
