package servicequotas

import (
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/servicequotas/driver"
)

// TestServiceQuotasSnapshot proves the requests keep their ids and times and
// the set quotas their values, and that a later request takes a new id.
func TestServiceQuotasSnapshot(t *testing.T) {
	ctx := t.Context()
	src, clock := newMock()

	src.SetQuota(&driver.Quota{ServiceCode: "svc", QuotaCode: "L-1", DefaultValue: 7})
	requireNoError(t, src.SetQuotaValue("s3", "L-DC2B2D3D", 250))

	first, err := src.RequestServiceQuotaIncrease(ctx, testService, testQuota, 64)
	requireNoError(t, err)

	clock.Advance(time.Hour)

	second, err := src.RequestServiceQuotaIncrease(ctx, testService, testQuota, 128)
	requireNoError(t, err)

	// Both were approved when they were made.
	first.Status, second.Status = driver.StatusApproved, driver.StatusApproved

	seg, err := snapshottest.Take(ctx, src, snapshot.Options{})
	requireNoError(t, err)

	dst, _ := newMock()

	_, err = dst.RequestServiceQuotaIncrease(ctx, "vpc", "L-F678F1CE", 9)
	requireNoError(t, err)
	requireNoError(t, dst.Restore(ctx, seg))

	hist, err := dst.ListRequestedServiceQuotaChangeHistory(ctx, "", "")
	requireNoError(t, err)

	if !slices.Equal(hist, []driver.ChangeRequest{*second, *first}) {
		t.Fatalf("restored requests = %+v, want %+v and %+v", hist, second, first)
	}

	if q := getQuota(t, dst, "s3", "L-DC2B2D3D"); q.Value != 250 {
		t.Fatalf("restored value = %v, want 250", q.Value)
	}

	if q := getQuota(t, dst, "svc", "L-1"); q.Value != 7 {
		t.Fatalf("restored added quota = %+v, want value 7", q)
	}

	third, err := dst.RequestServiceQuotaIncrease(ctx, testService, testQuota, 256)
	requireNoError(t, err)

	if third.ID == first.ID || third.ID == second.ID {
		t.Fatalf("a request after the restore reuses id %s", third.ID)
	}

	requireNoError(t, dst.Restore(ctx, snapshot.Segment{}))

	if hist, err = dst.ListRequestedServiceQuotaChangeHistory(ctx, "", ""); err != nil || len(hist) != 0 {
		t.Fatalf("requests after restoring an empty snapshot = %+v, %v, want none", hist, err)
	}
}

// TestServiceQuotasConcurrent requests, reads and snapshots at the same time;
// it is meant for -race.
func TestServiceQuotasConcurrent(t *testing.T) {
	const workers = 8

	ctx := t.Context()
	m, _ := newMock()

	var wg sync.WaitGroup

	// Each worker has a quota of its own: the approval of one request leaves no
	// room for an equal one.
	vpc, err := m.ListServiceQuotas(ctx, "vpc")
	requireNoError(t, err)

	for i := range workers {
		wg.Add(3)

		go func() {
			defer wg.Done()

			if _, err := m.RequestServiceQuotaIncrease(ctx, "vpc", vpc[i].QuotaCode, 1e6); err != nil {
				t.Errorf("request: %v", err)
			}
		}()

		go func() {
			defer wg.Done()

			if err := m.SetQuotaValue("s3", "L-DC2B2D3D", float64(200+i)); err != nil {
				t.Errorf("set value: %v", err)
			}

			_, _ = m.ListServiceQuotas(ctx, "")
		}()

		go func() {
			defer wg.Done()

			if _, err := snapshottest.Take(ctx, m, snapshot.Options{}); err != nil {
				t.Errorf("snapshot: %v", err)
			}
		}()
	}

	wg.Wait()

	hist, err := m.ListRequestedServiceQuotaChangeHistory(ctx, "", "")
	requireNoError(t, err)

	ids := map[string]bool{}
	for i := range hist {
		ids[hist[i].ID] = true
	}

	if len(ids) != workers {
		t.Fatalf("%d requests have %d distinct ids, want %d", len(hist), len(ids), workers)
	}
}

// TestRestoreQuotasAndRequestsAlone proves a segment with the two fields every
// region with changes has, and none of the others, restores in full.
func TestRestoreQuotasAndRequestsAlone(t *testing.T) {
	ctx := t.Context()
	m, _ := newMock()

	requireNoError(t, m.Restore(ctx, snapshot.Segment{State: []byte(`{
		"quotas":{"s3/L-DC2B2D3D":{"serviceCode":"s3","serviceName":"Amazon S3","quotaCode":"L-DC2B2D3D","quotaName":"Buckets",
			"unit":"None","defaultValue":100,"value":250,"adjustable":true,"globalQuota":false}},
		"requests":[{"id":"r-1","quotaArn":"arn:aws:servicequotas:us-east-1:123456789012:vpc/L-F678F1CE","serviceCode":"vpc",
			"serviceName":"Amazon VPC","quotaCode":"L-F678F1CE","quotaName":"VPCs per Region","unit":"None","desiredValue":42,
			"status":"PENDING","globalQuota":false,"created":"2026-01-02T03:04:05Z","lastUpdated":"2026-01-02T03:04:05Z"}]}`)}))

	q, err := m.GetServiceQuota(ctx, "s3", "L-DC2B2D3D")
	requireNoError(t, err)

	if q.Value != 250 || q.DefaultValue != 100 {
		t.Fatalf("quota = %+v, want value 250 over the default 100", q)
	}

	// The request has no review of its own, so it stays open until it is decided.
	hist, err := m.ListRequestedServiceQuotaChangeHistory(ctx, "vpc", "")
	requireNoError(t, err)

	if len(hist) != 1 || hist[0].ID != "r-1" || hist[0].Status != driver.StatusPending {
		t.Fatalf("history = %+v, want the pending request r-1", hist)
	}

	_, err = m.ResolveRequest(ctx, "r-1", driver.StatusApproved)
	requireNoError(t, err)

	if q, err = m.GetServiceQuota(ctx, "vpc", "L-F678F1CE"); err != nil || q.Value != 42 {
		t.Fatalf("quota = %+v, %v, want the approved value 42", q, err)
	}
}
