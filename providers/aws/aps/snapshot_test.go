package aps_test

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

// TestSnapshotRoundTrip proves a snapshot/restore round-trip preserves
// workspaces and their child resources under their original identities, so the
// computed arn, prometheusEndpoint, createdAt and the verbatim definition blobs
// survive a restart transparently.
func TestSnapshotRoundTrip(t *testing.T) {
	ctx := context.Background()
	src := newMock()

	ws := createWorkspace(t, src, "snap")

	const (
		data   = "Z3JvdXBzOgogIC0gbmFtZTogZwogICAgcnVsZXM6CiAgICAgIC0gcmVjb3JkOiB1cDpzdW0KICAgICAgICBleHByOiBzdW0odXApCg=="
		amData = "YWxlcnRtYW5hZ2VyX2NvbmZpZzogfAogIHJvdXRlOgogICAgcmVjZWl2ZXI6IGRlZmF1bHQKICByZWNlaXZlcnM6CiAgICAtIG5hbWU6IGRlZmF1bHQK"
	)

	_, err := src.CreateRuleGroupsNamespace(ctx, &driver.RuleGroupsNamespaceInput{
		WorkspaceID: ws.WorkspaceID, Name: "rules", Data: data,
	})
	requireNoError(t, err)

	_, err = src.CreateAlertManagerDefinition(ctx, ws.WorkspaceID, amData)
	requireNoError(t, err)

	raw, err := src.Snapshot(ctx, true)
	requireNoError(t, err)

	dst := newMock()
	requireNoError(t, dst.Restore(ctx, raw))

	restored, err := dst.DescribeWorkspace(ctx, ws.WorkspaceID)
	requireNoError(t, err)

	if restored.Arn != ws.Arn || restored.PrometheusEndpoint != ws.PrometheusEndpoint ||
		!restored.CreatedAt.Equal(ws.CreatedAt) {
		t.Fatalf("workspace identity drifted after restore: %+v", restored)
	}

	ns, err := dst.DescribeRuleGroupsNamespace(ctx, ws.WorkspaceID, "rules")
	requireNoError(t, err)

	if ns.Data != data {
		t.Fatalf("rule groups data not preserved: %q", ns.Data)
	}

	def, err := dst.DescribeAlertManagerDefinition(ctx, ws.WorkspaceID)
	requireNoError(t, err)

	if def.Data != amData {
		t.Fatalf("alert manager data not preserved: %q", def.Data)
	}
}

// TestSnapshotNewResources covers the workspace settings, anomaly detectors and
// scrapers.
func TestSnapshotNewResources(t *testing.T) {
	ctx := context.Background()
	src := newMock()
	ws := createWorkspace(t, src, "snap")

	_, err := src.CreateQueryLoggingConfiguration(ctx, queryLogging(ws.WorkspaceID, 9))
	requireNoError(t, err)
	_, err = src.UpdateWorkspaceConfiguration(ctx, &driver.UpdateWorkspaceConfigurationInput{
		WorkspaceID: ws.WorkspaceID, RetentionPeriodInDays: ptr(int32(7)),
	})
	requireNoError(t, err)
	policy, err := src.PutResourcePolicy(ctx, &driver.PutResourcePolicyInput{WorkspaceID: ws.WorkspaceID, Document: policyJSON})
	requireNoError(t, err)
	detector, err := src.CreateAnomalyDetector(ctx, detectorInput(ws.WorkspaceID))
	requireNoError(t, err)
	scraper, err := src.CreateScraper(ctx, scraperInput(ws.Arn))
	requireNoError(t, err)
	_, err = src.UpdateScraperLoggingConfiguration(ctx, &driver.UpdateScraperLoggingConfigurationInput{
		ScraperID: scraper.ScraperID, LogGroupArn: logGroup,
	})
	requireNoError(t, err)

	raw, err := src.Snapshot(ctx, true)
	requireNoError(t, err)

	dst := newMock()
	requireNoError(t, dst.Restore(ctx, raw))

	again, err := dst.Snapshot(ctx, true)
	requireNoError(t, err)

	if string(raw) != string(again) {
		t.Fatalf("snapshot changed across a restore:\n%s\n%s", raw, again)
	}

	ql, err := dst.DescribeQueryLoggingConfiguration(ctx, ws.WorkspaceID)
	requireNoError(t, err)
	cfg, err := dst.DescribeWorkspaceConfiguration(ctx, ws.WorkspaceID)
	requireNoError(t, err)
	p, err := dst.DescribeResourcePolicy(ctx, ws.WorkspaceID)
	requireNoError(t, err)
	d, err := dst.DescribeAnomalyDetector(ctx, ws.WorkspaceID, detector.DetectorID)
	requireNoError(t, err)
	s, err := dst.DescribeScraper(ctx, scraper.ScraperID)
	requireNoError(t, err)

	if *ql.Destinations[0].QSPThreshold != 9 || cfg.RetentionPeriodInDays != 7 || p.RevisionID != policy.RevisionID ||
		d.Arn != detector.Arn || s.RoleArn != scraper.RoleArn || s.Logging == nil {
		t.Fatalf("restored state: %+v %+v %+v %+v %+v", ql, cfg, p, d, s)
	}
}

// TestRestoreOldSnapshot restores a snapshot written before workspaces had a
// configuration and before definitions were validated.
func TestRestoreOldSnapshot(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	old := `{"workspaces":{"ws-old":{"WorkspaceID":"ws-old","Arn":"arn:aws:aps:us-east-1:123456789012:workspace/ws-old",` +
		`"Status":"ACTIVE","CreatedAt":"2025-01-01T00:00:00Z","RuleGroups":{` +
		`"good":{"Name":"good","Data":"` + b64(validRules) + `","Status":"ACTIVE"},` +
		`"junk":{"Name":"junk","Data":"Zm9vCg==","Status":"ACTIVE"}}}}}`
	requireNoError(t, m.Restore(ctx, []byte(old)))

	cfg, err := m.DescribeWorkspaceConfiguration(ctx, "ws-old")
	requireNoError(t, err)

	if cfg.RetentionPeriodInDays != 150 || cfg.RuleQueryOffsetInSeconds != 0 || cfg.Status != driver.StatusActive {
		t.Fatalf("configuration of an old workspace = %+v", cfg)
	}

	good, err := m.DescribeRuleGroupsNamespace(ctx, "ws-old", "good")
	requireNoError(t, err)
	junk, err := m.DescribeRuleGroupsNamespace(ctx, "ws-old", "junk")
	requireNoError(t, err)

	if good.RuleCount != 2 || junk.Data != "Zm9vCg==" {
		t.Fatalf("restored namespaces = %+v, %+v", good, junk)
	}
}
