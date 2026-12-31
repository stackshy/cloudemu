package managedidentity_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/msi/armmsi"
)

// TestFICListTopAndNextLink verifies federated identity credential listing
// honors $top and follows nextLink until every credential has been returned once.
func TestFICListTopAndNextLink(t *testing.T) {
	client, ts := newClient(t)
	ctx := context.Background()

	const (
		rg       = "rg-1"
		identity = "id-page"
		apiVer   = "api-version=2023-01-31"
	)

	ensureRG(t, ts, testSub, rg)

	if _, err := client.CreateOrUpdate(ctx, rg, identity, armmsi.Identity{
		Location: to.Ptr("eastus"),
	}, nil); err != nil {
		t.Fatalf("create identity: %v", err)
	}

	baseURL := fmt.Sprintf("%s/subscriptions/%s/resourceGroups/%s/providers/Microsoft.ManagedIdentity/userAssignedIdentities/%s/federatedIdentityCredentials",
		ts.URL, testSub, rg, identity)

	for i := range 4 {
		name := fmt.Sprintf("fic-%d", i)
		body := fmt.Sprintf(`{"properties":{"issuer":"https://issuer.example","subject":"sub-%d","audiences":["api://AzureADTokenExchange"]}}`, i)

		req, err := http.NewRequestWithContext(ctx, http.MethodPut, baseURL+"/"+name+"?"+apiVer, strings.NewReader(body))
		if err != nil {
			t.Fatalf("new PUT request: %v", err)
		}

		req.Header.Set("Content-Type", "application/json")

		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatalf("PUT %s: %v", name, err)
		}

		_ = resp.Body.Close()

		if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
			t.Fatalf("PUT %s status = %d", name, resp.StatusCode)
		}
	}

	var (
		got   []string
		pages int
	)

	nextURL := baseURL + "?" + apiVer + "&$top=2"
	for nextURL != "" {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, nextURL, nil)
		if err != nil {
			t.Fatalf("new GET request: %v", err)
		}

		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", nextURL, err)
		}

		var page struct {
			Value []struct {
				Name string `json:"name"`
			} `json:"value"`
			NextLink string `json:"nextLink"`
		}

		err = json.NewDecoder(resp.Body).Decode(&page)
		_ = resp.Body.Close()

		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: status=%d err=%v", nextURL, resp.StatusCode, err)
		}

		pages++
		if len(page.Value) != 2 {
			t.Fatalf("page %d: got %d items, want 2", pages, len(page.Value))
		}

		if pages == 1 && !strings.Contains(page.NextLink, "%24skip=2") {
			t.Fatalf("page 1 nextLink = %q, want %%24skip=2", page.NextLink)
		}

		for _, item := range page.Value {
			got = append(got, item.Name)
		}

		nextURL = page.NextLink
	}

	if pages != 2 {
		t.Fatalf("got %d pages, want 2", pages)
	}

	want := []string{"fic-0", "fic-1", "fic-2", "fic-3"}
	if !slices.Equal(got, want) {
		t.Fatalf("collected credentials = %v, want %v", got, want)
	}
}
