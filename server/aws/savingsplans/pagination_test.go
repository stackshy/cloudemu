package savingsplans

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	spprov "github.com/stackshy/cloudemu/v2/providers/aws/savingsplans"
)

const (
	storeTestAccount  = "123456789012"
	storeTestRegion   = "us-east-1"
	storeTestOffering = "sp-offering-compute-1yr-no"
)

// describePage drives DescribeSavingsPlans through the handler and returns the
// page's plan ids and nextToken.
func describePage(t *testing.T, h *Handler, body string) (ids []string, next string) {
	t.Helper()

	req := httptest.NewRequest(http.MethodPost, "/DescribeSavingsPlans", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("DescribeSavingsPlans %s: status %d: %s", body, rec.Code, rec.Body.String())
	}

	var out struct {
		SavingsPlans []struct {
			ID string `json:"savingsPlanId"`
		} `json:"savingsPlans"`
		NextToken string `json:"nextToken"`
	}

	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}

	for _, p := range out.SavingsPlans {
		ids = append(ids, p.ID)
	}

	return ids, out.NextToken
}

// putPlans loads plans with the given ids through the provider's restore, so
// the test controls the id order the cursor pages on.
func putPlans(t *testing.T, sp *spprov.Mock, now time.Time, ids ...string) {
	t.Helper()

	plans := map[string]*spprov.Plan{}
	for _, id := range ids {
		plans[id] = &spprov.Plan{
			ID: id, ARN: "arn:aws:savingsplans::" + storeTestAccount + ":savingsplan/" + id, OfferingID: storeTestOffering,
			Commitment: "1", Currency: spprov.CurrencyUSD, Region: storeTestRegion, PlanType: "Compute",
			TermSeconds: int64(time.Hour / time.Second), Start: now, End: now.Add(time.Hour), State: "active",
		}
	}

	raw, err := json.Marshal(map[string]any{"plans": plans})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	if err := sp.Restore(context.Background(), raw); err != nil {
		t.Fatalf("restore: %v", err)
	}
}

// TestDescribeSavingsPlansPagesStayStableAcrossInserts is the regression test
// for offset tokens over the id-sorted plan list: a plan created between page
// calls that sorts before the cursor must not shift the next page (repeating an
// already-returned plan).
func TestDescribeSavingsPlansPagesStayStableAcrossInserts(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2024, time.January, 1, 0, 0, 0, 0, time.UTC))
	sp := spprov.New(config.NewOptions(config.WithClock(clock), config.WithAccountID(storeTestAccount), config.WithRegion(storeTestRegion)))
	h := New(sp)

	putPlans(t, sp, clock.Now(), "b", "d", "f")

	first, next := describePage(t, h, `{"maxResults":2}`)
	if strings.Join(first, ",") != "b,d" || next == "" {
		t.Fatalf("page1 = %v next=%q", first, next)
	}

	// A plan that sorts before the cursor arrives between the two calls.
	putPlans(t, sp, clock.Now(), "a", "b", "d", "f")

	second, last := describePage(t, h, `{"maxResults":2,"nextToken":"`+next+`"}`)
	if strings.Join(second, ",") != "f" || last != "" {
		t.Fatalf("page2 = %v next=%q, want [f] and no token", second, last)
	}
}
