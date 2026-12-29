package insightscomponents

import (
	"path"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/insightscomponents/driver"
)

const testID = "/subscriptions/s/resourceGroups/r/providers/Microsoft.Insights/components/c"

var testRef = driver.ComponentRef{Subscription: "s", ResourceGroup: "r", Name: "c"}

func createComponent(t *testing.T, m *Mock) *driver.Component {
	t.Helper()

	c, err := m.CreateOrUpdateComponent(t.Context(), testRef, &driver.ComponentInput{Location: "eastus"})
	if err != nil {
		t.Fatal(err)
	}

	return c
}

func newTestMock() *Mock {
	return New(config.NewFakeClock(time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)))
}

func newKey(id string) *driver.APIKeyInput {
	return &driver.APIKeyInput{Name: "k" + id, LinkedReadProperties: []string{testID + "/api"}}
}

func TestAPIKeyValidationAndLifecycle(t *testing.T) {
	m := newTestMock()

	if _, err := m.CreateAPIKey(t.Context(), testRef, newKey("1")); !cerrors.IsNotFound(err) {
		t.Fatalf("missing component: %v", err)
	}

	createComponent(t, m)

	bad := []*driver.APIKeyInput{
		{Name: " ", LinkedReadProperties: []string{testID + "/api"}},
		{Name: "k"},
		{Name: "k", LinkedWriteProperties: []string{"/subscriptions/other/api"}},
	}

	for _, k := range bad {
		if _, err := m.CreateAPIKey(t.Context(), testRef, k); !cerrors.IsInvalidArgument(err) {
			t.Fatalf("key %+v: %v", k, err)
		}
	}

	got, err := m.CreateAPIKey(t.Context(), testRef, newKey("1"))
	if err != nil || len(got.Key) != 2*apiKeyBytes {
		t.Fatalf("create: %v %+v", err, got)
	}

	keyID := path.Base(got.ID)

	if k, err := m.GetAPIKey(t.Context(), testRef, keyID); err != nil || k.Name != "k1" {
		t.Fatalf("get: %v %v", k, err)
	}

	missing := driver.ComponentRef{Subscription: "s", ResourceGroup: "r", Name: "nope"}
	if _, err := m.GetAPIKey(t.Context(), missing, keyID); !cerrors.IsNotFound(err) {
		t.Fatal("key found on a missing component")
	}

	if k, err := m.DeleteAPIKey(t.Context(), testRef, keyID); err != nil || k.Name != "k1" {
		t.Fatalf("delete: %v %v", k, err)
	}

	if _, err := m.DeleteAPIKey(t.Context(), testRef, keyID); cerrors.ReasonOf(err) != driver.ReasonAPIKeyNotFound {
		t.Fatal("second delete succeeded")
	}

	if _, err := m.GetAPIKey(t.Context(), testRef, keyID); cerrors.ReasonOf(err) != driver.ReasonAPIKeyNotFound {
		t.Fatal("deleted key still readable")
	}
}

func TestAPIKeyLimitUnderConcurrency(t *testing.T) {
	m := newTestMock()
	createComponent(t, m)

	var (
		wg sync.WaitGroup
		mu sync.Mutex
		ok int
	)

	for i := range 25 {
		wg.Add(1)

		go func() {
			defer wg.Done()

			if _, err := m.CreateAPIKey(t.Context(), testRef, newKey(strconv.Itoa(i))); err == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		}()
	}

	wg.Wait()

	keys, err := m.ListAPIKeys(t.Context(), testRef)
	if err != nil || ok != maxAPIKeys || len(keys) != maxAPIKeys {
		t.Fatalf("accepted %d, stored %d, want %d (%v)", ok, len(keys), maxAPIKeys, err)
	}
}

func TestCreateTimeUsesClock(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC))
	m := New(clock)

	if c := createComponent(t, m); c.CreationDate != "2025-01-02T03:04:05+00:00" {
		t.Fatalf("CreationDate = %q", c.CreationDate)
	}

	clock.Advance(time.Hour)

	// A replace keeps the stored create time.
	if c := createComponent(t, m); c.CreationDate != "2025-01-02T03:04:05+00:00" {
		t.Fatalf("replaced CreationDate = %q", c.CreationDate)
	}

	k1, err := m.CreateAPIKey(t.Context(), testRef, newKey("1"))
	if err != nil {
		t.Fatal(err)
	}

	k2, err := m.CreateAPIKey(t.Context(), testRef, newKey("1"))
	if err != nil {
		t.Fatal(err)
	}

	if k1.CreatedDate != "2025-01-02T04:04:05+00:00" || k1.ID == k2.ID {
		t.Fatalf("keys: %q %q / %q", k1.CreatedDate, k1.ID, k2.ID)
	}
}

func TestConnectionStringNamesTheRegion(t *testing.T) {
	for location, region := range map[string]string{"": "westus2", "South Central US": "southcentralus"} {
		c, err := newTestMock().CreateOrUpdateComponent(t.Context(), testRef, &driver.ComponentInput{Location: location})
		if err != nil {
			t.Fatal(err)
		}

		if got := c.ConnectionString(); !strings.Contains(got, "IngestionEndpoint=https://"+region+".in.applicationinsights.azure.com/;") {
			t.Errorf("location %q: connection string = %s, want region %s", location, got, region)
		}
	}
}
