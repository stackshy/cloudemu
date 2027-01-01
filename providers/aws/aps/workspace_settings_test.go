package aps_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/aws/aps"
	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

const (
	logGroup     = "arn:aws:logs:us-east-1:123456789012:log-group:/aps/q:*"
	policyJSON   = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"123456789012"},"Action":"aps:QueryMetrics","Resource":"*"}]}`
	policyJSONV2 = `{"Version":"2012-10-17","Statement":{"Effect":"Deny","Principal":"*","Action":["aps:RemoteWrite"],"Resource":"*"}}`
)

func ptr[T any](v T) *T { return &v }

func queryLogging(id string, threshold int64) *driver.QueryLoggingConfigurationInput {
	return &driver.QueryLoggingConfigurationInput{
		WorkspaceID:  id,
		Destinations: []driver.QueryLoggingDestination{{LogGroupArn: logGroup, QSPThreshold: &threshold}},
	}
}

func TestQueryLoggingLifecycle(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	id := createWorkspace(t, m, "ql").WorkspaceID

	_, err := m.DescribeQueryLoggingConfiguration(ctx, id)
	assertException(t, err, driver.ExResourceNotFound)
	_, err = m.UpdateQueryLoggingConfiguration(ctx, queryLogging(id, 1))
	assertException(t, err, driver.ExResourceNotFound)
	assertException(t, m.DeleteQueryLoggingConfiguration(ctx, id), driver.ExResourceNotFound)

	in := queryLogging(id, 100)
	in.ClientToken = "tok"

	_, err = m.CreateQueryLoggingConfiguration(ctx, in)
	requireNoError(t, err)

	// A retry replays, anything else conflicts.
	_, err = m.CreateQueryLoggingConfiguration(ctx, in)
	requireNoError(t, err)
	_, err = m.CreateQueryLoggingConfiguration(ctx, queryLogging(id, 100))
	assertException(t, err, driver.ExConflict)

	// The stored threshold does not alias the caller's.
	*in.Destinations[0].QSPThreshold = 7

	stored, err := m.DescribeQueryLoggingConfiguration(ctx, id)
	requireNoError(t, err)

	if *stored.Destinations[0].QSPThreshold != 100 {
		t.Fatalf("stored threshold = %d, want 100", *stored.Destinations[0].QSPThreshold)
	}

	_, err = m.UpdateQueryLoggingConfiguration(ctx, queryLogging(id, 0))
	requireNoError(t, err)

	got, err := m.DescribeQueryLoggingConfiguration(ctx, id)
	requireNoError(t, err)

	if len(got.Destinations) != 1 || *got.Destinations[0].QSPThreshold != 0 || got.Status != driver.StatusActive {
		t.Fatalf("query logging = %+v", got)
	}

	requireNoError(t, m.DeleteQueryLoggingConfiguration(ctx, id))

	// The token of the deleted configuration must not replay a later one.
	_, err = m.CreateQueryLoggingConfiguration(ctx, queryLogging(id, 5))
	requireNoError(t, err)
	_, err = m.CreateQueryLoggingConfiguration(ctx, in)
	assertException(t, err, driver.ExConflict)
}

func TestQueryLoggingValidation(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	id := createWorkspace(t, m, "ql").WorkspaceID

	two := queryLogging(id, 1)
	two.Destinations = append(two.Destinations, two.Destinations[0])
	noThreshold := queryLogging(id, 1)
	noThreshold.Destinations[0].QSPThreshold = nil
	badArn := queryLogging(id, 1)
	badArn.Destinations[0].LogGroupArn = strings.TrimSuffix(logGroup, ":*")

	for _, in := range []*driver.QueryLoggingConfigurationInput{
		{WorkspaceID: id}, two, noThreshold, badArn, queryLogging(id, -1),
	} {
		_, err := m.CreateQueryLoggingConfiguration(ctx, in)
		assertException(t, err, driver.ExValidation)
	}

	_, err := m.CreateQueryLoggingConfiguration(ctx, queryLogging("ws-missing", 1))
	assertException(t, err, driver.ExResourceNotFound)
}

func TestWorkspaceConfiguration(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	id := createWorkspace(t, m, "cfg").WorkspaceID

	got, err := m.DescribeWorkspaceConfiguration(ctx, id)
	requireNoError(t, err)

	if got.RetentionPeriodInDays != 150 || got.OutOfOrderTimeWindowInSeconds != 60 || got.RuleQueryOffsetInSeconds != 60 ||
		got.Status != driver.StatusActive {
		t.Fatalf("defaults = %+v", got)
	}

	limits := []driver.LabelSetLimit{
		{LabelSet: map[string]string{"env": "prod"}, Limits: &driver.LabelSetLimits{MaxSeries: ptr(int64(1000))}},
		{LabelSet: map[string]string{}, Limits: &driver.LabelSetLimits{MaxSeries: ptr(int64(5))}},
	}

	_, err = m.UpdateWorkspaceConfiguration(ctx, &driver.UpdateWorkspaceConfigurationInput{WorkspaceID: id, LimitsPerLabelSet: limits})
	requireNoError(t, err)

	limits[0].LabelSet["env"] = "mutated"

	_, err = m.UpdateWorkspaceConfiguration(ctx, &driver.UpdateWorkspaceConfigurationInput{
		WorkspaceID: id, RetentionPeriodInDays: ptr(int32(30)), OutOfOrderTimeWindowInSeconds: ptr(int32(0)),
	})
	requireNoError(t, err)

	got, err = m.DescribeWorkspaceConfiguration(ctx, id)
	requireNoError(t, err)

	if got.RetentionPeriodInDays != 30 || got.OutOfOrderTimeWindowInSeconds != 0 || got.RuleQueryOffsetInSeconds != 60 ||
		len(got.LimitsPerLabelSet) != 2 || got.LimitsPerLabelSet[0].LabelSet["env"] != "prod" {
		t.Fatalf("after partial update = %+v", got)
	}

	_, err = m.UpdateWorkspaceConfiguration(ctx, &driver.UpdateWorkspaceConfigurationInput{
		WorkspaceID: id, LimitsPerLabelSet: []driver.LabelSetLimit{},
	})
	requireNoError(t, err)

	got, err = m.DescribeWorkspaceConfiguration(ctx, id)
	requireNoError(t, err)

	if len(got.LimitsPerLabelSet) != 0 {
		t.Fatalf("limits not cleared: %+v", got.LimitsPerLabelSet)
	}

	_, err = m.DescribeWorkspaceConfiguration(ctx, "ws-missing")
	assertException(t, err, driver.ExResourceNotFound)
}

func TestWorkspaceConfigurationValidation(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	id := createWorkspace(t, m, "cfg").WorkspaceID

	set := func(labels map[string]string) driver.UpdateWorkspaceConfigurationInput {
		return driver.UpdateWorkspaceConfigurationInput{LimitsPerLabelSet: []driver.LabelSetLimit{{LabelSet: labels, Limits: &driver.LabelSetLimits{}}}}
	}

	for name, in := range map[string]driver.UpdateWorkspaceConfigurationInput{
		"nothing":            {},
		"zero retention":     {RetentionPeriodInDays: ptr(int32(0))},
		"long retention":     {RetentionPeriodInDays: ptr(int32(1096))},
		"negative window":    {OutOfOrderTimeWindowInSeconds: ptr(int32(-1))},
		"long offset":        {RuleQueryOffsetInSeconds: ptr(int32(86401))},
		"bad label name":     set(map[string]string{"a-b": "c"}),
		"blank label value":  set(map[string]string{"a": " "}),
		"bad metric name":    set(map[string]string{"__name__": "a b"}),
		"negative maxSeries": {LimitsPerLabelSet: []driver.LabelSetLimit{{LabelSet: map[string]string{}, Limits: &driver.LabelSetLimits{MaxSeries: ptr(int64(-1))}}}},
		"repeated label set": {LimitsPerLabelSet: []driver.LabelSetLimit{
			{LabelSet: map[string]string{}, Limits: &driver.LabelSetLimits{}}, {LabelSet: map[string]string{}, Limits: &driver.LabelSetLimits{}},
		}},
		"no label set": {LimitsPerLabelSet: []driver.LabelSetLimit{{Limits: &driver.LabelSetLimits{}}}},
		"no limits":    {LimitsPerLabelSet: []driver.LabelSetLimit{{LabelSet: map[string]string{}}}},
	} {
		in.WorkspaceID = id

		if _, err := m.UpdateWorkspaceConfiguration(ctx, &in); err == nil {
			t.Errorf("%s: no error", name)
		} else {
			assertException(t, err, driver.ExValidation)
		}
	}

	_, err := m.UpdateWorkspaceConfiguration(ctx, &driver.UpdateWorkspaceConfigurationInput{
		WorkspaceID: id, OutOfOrderTimeWindowInSeconds: ptr(int32(601)),
	})
	assertQuota(t, err, "L-719BEE64")

	_, err = m.UpdateWorkspaceConfiguration(ctx, &driver.UpdateWorkspaceConfigurationInput{
		WorkspaceID: id, LimitsPerLabelSet: make([]driver.LabelSetLimit, 101),
	})
	assertQuota(t, err, "L-2C2449DB")
}

func TestResourcePolicyLifecycle(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	id := createWorkspace(t, m, "pol").WorkspaceID

	_, err := m.DescribeResourcePolicy(ctx, id)
	assertException(t, err, driver.ExResourceNotFound)
	assertException(t, m.DeleteResourcePolicy(ctx, id, ""), driver.ExResourceNotFound)

	put := func(doc, revision, token string) (*driver.ResourcePolicy, error) {
		return m.PutResourcePolicy(ctx, &driver.PutResourcePolicyInput{
			WorkspaceID: id, Document: doc, RevisionID: revision, ClientToken: token,
		})
	}

	_, err = put(policyJSON, "stale", "")
	assertException(t, err, driver.ExConflict)

	first, err := put(policyJSON, driver.NoPolicyRevision, "tok")
	requireNoError(t, err)

	replay, err := put(policyJSON, driver.NoPolicyRevision, "tok")
	requireNoError(t, err)

	if replay.RevisionID != first.RevisionID {
		t.Fatalf("retry minted revision %s, want %s", replay.RevisionID, first.RevisionID)
	}

	_, err = put(policyJSON, driver.NoPolicyRevision, "other")
	assertException(t, err, driver.ExConflict)

	second, err := put(policyJSONV2, first.RevisionID, "")
	requireNoError(t, err)

	got, err := m.DescribeResourcePolicy(ctx, id)
	requireNoError(t, err)

	if second.RevisionID == first.RevisionID || got.Document != policyJSONV2 || got.RevisionID != second.RevisionID {
		t.Fatalf("policy after second put = %+v", got)
	}

	assertException(t, m.DeleteResourcePolicy(ctx, id, first.RevisionID), driver.ExConflict)
	requireNoError(t, m.DeleteResourcePolicy(ctx, id, second.RevisionID))

	for _, doc := range []string{
		"", "nope", `{}`, `{"Statement":[]}`, `{"Statement":[{"Effect":"Maybe","Principal":"*","Action":"*"}]}`,
		`{"Statement":[{"Effect":"Allow","Action":"*"}]}`, `{"Statement":[{"Effect":"Allow","Principal":"*"}]}`,
	} {
		_, err = put(doc, "", "")
		assertException(t, err, driver.ExValidation)
	}
}

func TestWorkspaceAliasRules(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	ws := createWorkspace(t, m, "  prod  ")
	if ws.Alias != "prod" {
		t.Fatalf("alias = %q, want it trimmed", ws.Alias)
	}

	_, err := m.CreateWorkspace(ctx, &driver.CreateWorkspaceInput{Alias: strings.Repeat("a", 101)})
	assertException(t, err, driver.ExValidation)
	assertException(t, m.UpdateWorkspaceAlias(ctx, ws.WorkspaceID, strings.Repeat("a", 101)), driver.ExValidation)
	requireNoError(t, m.UpdateWorkspaceAlias(ctx, ws.WorkspaceID, " dev "))

	list, _, err := m.ListWorkspaces(ctx, " dev", driver.Page{})
	requireNoError(t, err)

	if len(list) != 1 || list[0].Alias != "dev" {
		t.Fatalf("list = %+v", list)
	}
}

func TestWorkspaceQuota(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		fail error
		made int
	)

	for range 40 {
		wg.Go(func() {
			_, err := m.CreateWorkspace(ctx, &driver.CreateWorkspaceInput{})

			mu.Lock()
			defer mu.Unlock()

			if err == nil {
				made++
			} else {
				fail = err
			}
		})
	}

	wg.Wait()

	if made != 25 {
		t.Fatalf("created %d workspaces, want 25", made)
	}

	assertQuota(t, fail, "L-8873DB23")

	list, _, err := m.ListWorkspaces(ctx, "", driver.Page{})
	requireNoError(t, err)
	requireNoError(t, m.DeleteWorkspace(ctx, list[0].WorkspaceID))
	_, err = m.CreateWorkspace(ctx, &driver.CreateWorkspaceInput{})
	requireNoError(t, err)
}

// TestAsyncSettle covers the CREATING and UPDATING windows every resource
// reports when async settling is on.
func TestAsyncSettle(t *testing.T) {
	ctx := context.Background()
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	m := aps.New(config.NewOptions(config.WithClock(clock), config.WithAsyncSettle()))

	ws := createWorkspace(t, m, "settle")
	id := ws.WorkspaceID

	if ws.Status != driver.StatusCreating {
		t.Errorf("workspace status = %s, want CREATING", ws.Status)
	}

	clock.Advance(time.Minute)

	_, err := m.CreateRuleGroupsNamespace(ctx, &driver.RuleGroupsNamespaceInput{WorkspaceID: id, Name: "ns", Data: b64(validRules)})
	requireNoError(t, err)
	_, err = m.CreateAlertManagerDefinition(ctx, id, b64(receiver("")))
	requireNoError(t, err)
	_, err = m.CreateLoggingConfiguration(ctx, id, logGroup)
	requireNoError(t, err)
	_, err = m.CreateQueryLoggingConfiguration(ctx, queryLogging(id, 1))
	requireNoError(t, err)
	_, err = m.PutResourcePolicy(ctx, &driver.PutResourcePolicyInput{WorkspaceID: id, Document: policyJSON})
	requireNoError(t, err)

	detector, err := m.CreateAnomalyDetector(ctx, detectorInput(id))
	requireNoError(t, err)
	scraper, err := m.CreateScraper(ctx, scraperInput(ws.Arn))
	requireNoError(t, err)

	statuses := func() map[string]string {
		w, err := m.DescribeWorkspace(ctx, id)
		requireNoError(t, err)
		ns, err := m.DescribeRuleGroupsNamespace(ctx, id, "ns")
		requireNoError(t, err)
		am, err := m.DescribeAlertManagerDefinition(ctx, id)
		requireNoError(t, err)
		lg, err := m.DescribeLoggingConfiguration(ctx, id)
		requireNoError(t, err)
		ql, err := m.DescribeQueryLoggingConfiguration(ctx, id)
		requireNoError(t, err)
		p, err := m.DescribeResourcePolicy(ctx, id)
		requireNoError(t, err)
		d, err := m.DescribeAnomalyDetector(ctx, id, detector.DetectorID)
		requireNoError(t, err)
		s, err := m.DescribeScraper(ctx, scraper.ScraperID)
		requireNoError(t, err)

		return map[string]string{
			"workspace": w.Status, "namespace": ns.Status, "alertmanager": am.Status, "logging": lg.Status,
			"querylogging": ql.Status, "policy": p.Status, "detector": d.Status, "scraper": s.Status,
		}
	}

	expect := func(want string, except ...string) {
		t.Helper()

		got := statuses()
		for _, k := range except {
			delete(got, k)
		}

		for k, v := range got {
			if v != want {
				t.Errorf("%s status = %s, want %s", k, v, want)
			}
		}
	}

	expect(driver.StatusCreating, "workspace")

	cfg, err := m.DescribeWorkspaceConfiguration(ctx, id)
	requireNoError(t, err)

	if cfg.Status != driver.StatusActive {
		t.Errorf("configuration status = %s, want ACTIVE", cfg.Status)
	}

	clock.Advance(time.Minute)
	expect(driver.StatusActive)

	_, err = m.PutRuleGroupsNamespace(ctx, &driver.RuleGroupsNamespaceInput{WorkspaceID: id, Name: "ns", Data: b64(validRules)})
	requireNoError(t, err)
	_, err = m.PutAlertManagerDefinition(ctx, id, b64(receiver("")))
	requireNoError(t, err)
	_, err = m.UpdateLoggingConfiguration(ctx, id, logGroup)
	requireNoError(t, err)
	_, err = m.UpdateQueryLoggingConfiguration(ctx, queryLogging(id, 2))
	requireNoError(t, err)
	_, err = m.PutResourcePolicy(ctx, &driver.PutResourcePolicyInput{WorkspaceID: id, Document: policyJSON})
	requireNoError(t, err)
	_, err = m.PutAnomalyDetector(ctx, &driver.PutAnomalyDetectorInput{
		AnomalyDetectorSettings: detectorInput(id).AnomalyDetectorSettings, WorkspaceID: id, DetectorID: detector.DetectorID,
	})
	requireNoError(t, err)
	_, err = m.UpdateScraper(ctx, &driver.UpdateScraperInput{ScraperID: scraper.ScraperID, Alias: "renamed"})
	requireNoError(t, err)

	cfg, err = m.UpdateWorkspaceConfiguration(ctx, &driver.UpdateWorkspaceConfigurationInput{
		WorkspaceID: id, RetentionPeriodInDays: ptr(int32(10)),
	})
	requireNoError(t, err)

	if cfg.Status != driver.StatusUpdating {
		t.Errorf("configuration status = %s, want UPDATING", cfg.Status)
	}

	expect(driver.StatusUpdating, "workspace")
	clock.Advance(time.Minute)
	expect(driver.StatusActive)
}

// TestAsyncSettleRefusesWrites checks that a workspace or scraper that is still
// settling refuses changes, but not tagging, reads and deletion.
func TestAsyncSettleRefusesWrites(t *testing.T) {
	ctx := context.Background()
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	m := aps.New(config.NewOptions(config.WithClock(clock), config.WithAsyncSettle()))
	ws := createWorkspace(t, m, "settle")
	id := ws.WorkspaceID

	writes := map[string]func() error{
		"alias": func() error { return m.UpdateWorkspaceAlias(ctx, id, "x") },
		"rules": func() error {
			_, err := m.CreateRuleGroupsNamespace(ctx, &driver.RuleGroupsNamespaceInput{WorkspaceID: id, Name: "ns", Data: b64(validRules)})
			return err
		},
		"alertmanager": func() error {
			_, err := m.PutAlertManagerDefinition(ctx, id, b64(receiver("")))
			return err
		},
		"logging": func() error {
			_, err := m.CreateLoggingConfiguration(ctx, id, logGroup)
			return err
		},
		"query logging": func() error {
			_, err := m.CreateQueryLoggingConfiguration(ctx, queryLogging(id, 1))
			return err
		},
		"policy": func() error {
			_, err := m.PutResourcePolicy(ctx, &driver.PutResourcePolicyInput{WorkspaceID: id, Document: policyJSON})
			return err
		},
		"configuration": func() error {
			_, err := m.UpdateWorkspaceConfiguration(ctx, &driver.UpdateWorkspaceConfigurationInput{
				WorkspaceID: id, RetentionPeriodInDays: ptr(int32(10)),
			})
			return err
		},
		"detector": func() error {
			_, err := m.CreateAnomalyDetector(ctx, detectorInput(id))
			return err
		},
	}

	for name, write := range writes {
		t.Run(name, func(t *testing.T) { assertException(t, write(), driver.ExConflict) })
	}

	requireNoError(t, m.TagResource(ctx, ws.Arn, map[string]string{"a": "b"}))
	clock.Advance(time.Minute)

	for _, write := range writes {
		requireNoError(t, write())
	}

	scraper, err := m.CreateScraper(ctx, scraperInput(ws.Arn))
	requireNoError(t, err)

	sid := scraper.ScraperID
	rename := func() error {
		_, err := m.UpdateScraper(ctx, &driver.UpdateScraperInput{ScraperID: sid, Alias: "renamed"})
		return err
	}
	setLogging := func() error {
		_, err := m.UpdateScraperLoggingConfiguration(ctx, &driver.UpdateScraperLoggingConfigurationInput{ScraperID: sid, LogGroupArn: logGroup})
		return err
	}

	assertException(t, rename(), driver.ExConflict)
	assertException(t, setLogging(), driver.ExConflict)
	requireNoError(t, m.TagResource(ctx, scraper.Arn, map[string]string{"a": "b"}))

	got, err := m.DescribeScraper(ctx, sid)
	requireNoError(t, err)

	if got.Status != driver.StatusCreating {
		t.Errorf("status after refused writes = %s, want CREATING", got.Status)
	}

	clock.Advance(time.Minute)
	requireNoError(t, rename())
	assertException(t, rename(), driver.ExConflict) // now UPDATING

	_, err = m.DeleteScraper(ctx, sid)
	requireNoError(t, err)
}

// TestConcurrentReadsAndWrites runs under -race: readers hold results while
// writers change the same workspace.
func TestConcurrentReadsAndWrites(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	ws := createWorkspace(t, m, "race")

	var wg sync.WaitGroup

	for range 8 {
		wg.Go(func() {
			for range 50 {
				_ = m.TagResource(ctx, ws.Arn, map[string]string{"k": "v"})
				_, _ = m.PutRuleGroupsNamespace(ctx, &driver.RuleGroupsNamespaceInput{
					WorkspaceID: ws.WorkspaceID, Name: "ns", Data: b64(validRules),
				})
				_, _ = m.CreateAnomalyDetector(ctx, detectorInput(ws.WorkspaceID))
			}
		})
		wg.Go(func() {
			for range 50 {
				_, _ = m.DescribeWorkspace(ctx, ws.WorkspaceID)
				_, _ = m.ListTagsForResource(ctx, ws.Arn)
				_, _, _ = m.ListAnomalyDetectors(ctx, ws.WorkspaceID, "", driver.Page{})
				_, _, _ = m.ListRuleGroupsNamespaces(ctx, ws.WorkspaceID, "", driver.Page{})
				_, _ = snapshottest.Take(ctx, m, snapshot.Options{IncludeBodies: true})
			}
		})
	}

	wg.Wait()
}
