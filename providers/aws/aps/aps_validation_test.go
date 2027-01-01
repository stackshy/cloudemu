package aps_test

import (
	"context"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

// assertField checks for a ValidationException that blames field.
func assertField(t *testing.T, err error, field string) {
	t.Helper()
	assertException(t, err, driver.ExValidation)

	if detail, _ := cerrors.DetailOf[driver.ErrorDetail](err); detail.Field != field {
		t.Fatalf("field = %q, want %q", detail.Field, field)
	}
}

// TestClientTokenOfEveryWrite checks that every operation that takes a client
// token refuses a malformed one, before it changes anything.
func TestClientTokenOfEveryWrite(t *testing.T) {
	m := newMock()
	ws := createWorkspace(t, m, "tokens")
	id := ws.WorkspaceID

	scraper, err := m.CreateScraper(context.Background(), scraperInput(ws.Arn))
	requireNoError(t, err)

	sid := scraper.ScraperID
	rules := &driver.RuleGroupsNamespaceInput{WorkspaceID: id, Name: "ns", Data: b64(validRules)}
	detector := detectorInput(id)
	put := &driver.PutAnomalyDetectorInput{
		AnomalyDetectorSettings: detector.AnomalyDetectorSettings, WorkspaceID: id, DetectorID: "ad-1",
	}
	policy := &driver.PutResourcePolicyInput{WorkspaceID: id, Document: policyJSON}
	configuration := &driver.UpdateWorkspaceConfigurationInput{WorkspaceID: id, RetentionPeriodInDays: ptr(int32(10))}
	scraperLogging := &driver.UpdateScraperLoggingConfigurationInput{ScraperID: sid, LogGroupArn: logGroup}

	writes := map[string]func(ctx context.Context) error{
		"CreateWorkspace": func(ctx context.Context) error {
			_, err := m.CreateWorkspace(ctx, &driver.CreateWorkspaceInput{})
			return err
		},
		"UpdateWorkspaceAlias": func(ctx context.Context) error { return m.UpdateWorkspaceAlias(ctx, id, "x") },
		"DeleteWorkspace":      func(ctx context.Context) error { return m.DeleteWorkspace(ctx, id) },

		"CreateRuleGroupsNamespace": func(ctx context.Context) error { _, err := m.CreateRuleGroupsNamespace(ctx, rules); return err },
		"PutRuleGroupsNamespace":    func(ctx context.Context) error { _, err := m.PutRuleGroupsNamespace(ctx, rules); return err },
		"DeleteRuleGroupsNamespace": func(ctx context.Context) error { return m.DeleteRuleGroupsNamespace(ctx, id, "ns") },

		"CreateAlertManagerDefinition": func(ctx context.Context) error {
			_, err := m.CreateAlertManagerDefinition(ctx, id, b64(receiver("")))
			return err
		},
		"PutAlertManagerDefinition": func(ctx context.Context) error {
			_, err := m.PutAlertManagerDefinition(ctx, id, b64(receiver("")))
			return err
		},
		"DeleteAlertManagerDefinition": func(ctx context.Context) error { return m.DeleteAlertManagerDefinition(ctx, id) },

		"CreateLoggingConfiguration": func(ctx context.Context) error { _, err := m.CreateLoggingConfiguration(ctx, id, logGroup); return err },
		"UpdateLoggingConfiguration": func(ctx context.Context) error { _, err := m.UpdateLoggingConfiguration(ctx, id, logGroup); return err },
		"DeleteLoggingConfiguration": func(ctx context.Context) error { return m.DeleteLoggingConfiguration(ctx, id) },

		"CreateQueryLoggingConfiguration": func(ctx context.Context) error {
			_, err := m.CreateQueryLoggingConfiguration(ctx, queryLogging(id, 1))
			return err
		},
		"UpdateQueryLoggingConfiguration": func(ctx context.Context) error {
			_, err := m.UpdateQueryLoggingConfiguration(ctx, queryLogging(id, 1))
			return err
		},
		"DeleteQueryLoggingConfiguration": func(ctx context.Context) error { return m.DeleteQueryLoggingConfiguration(ctx, id) },

		"UpdateWorkspaceConfiguration": func(ctx context.Context) error {
			_, err := m.UpdateWorkspaceConfiguration(ctx, configuration)
			return err
		},
		"PutResourcePolicy":    func(ctx context.Context) error { _, err := m.PutResourcePolicy(ctx, policy); return err },
		"DeleteResourcePolicy": func(ctx context.Context) error { return m.DeleteResourcePolicy(ctx, id, "") },

		"CreateAnomalyDetector": func(ctx context.Context) error { _, err := m.CreateAnomalyDetector(ctx, detector); return err },
		"PutAnomalyDetector":    func(ctx context.Context) error { _, err := m.PutAnomalyDetector(ctx, put); return err },
		"DeleteAnomalyDetector": func(ctx context.Context) error { return m.DeleteAnomalyDetector(ctx, id, "ad-1") },

		"CreateScraper": func(ctx context.Context) error { _, err := m.CreateScraper(ctx, scraperInput(ws.Arn)); return err },
		"UpdateScraper": func(ctx context.Context) error {
			_, err := m.UpdateScraper(ctx, &driver.UpdateScraperInput{ScraperID: sid, Alias: "renamed"})
			return err
		},
		"DeleteScraper": func(ctx context.Context) error { _, err := m.DeleteScraper(ctx, sid); return err },
		"UpdateScraperLoggingConfiguration": func(ctx context.Context) error {
			_, err := m.UpdateScraperLoggingConfiguration(ctx, scraperLogging)
			return err
		},
		"DeleteScraperLoggingConfiguration": func(ctx context.Context) error { return m.DeleteScraperLoggingConfiguration(ctx, sid) },
	}

	before := m.Generation()

	for name, write := range writes {
		t.Run(name, func(t *testing.T) {
			for _, bad := range []string{"", strings.Repeat("a", 65), "has space", "caf\u00e9"} {
				assertField(t, write(driver.WithClientToken(context.Background(), bad)), "clientToken")
			}
		})
	}

	if m.Generation() != before {
		t.Error("a refused write changed the state")
	}
}

// TestClientTokenOfAnInput checks the token a Go caller sets on an input.
func TestClientTokenOfAnInput(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	_, err := m.CreateWorkspace(ctx, &driver.CreateWorkspaceInput{ClientToken: "has space"})
	assertField(t, err, "clientToken")

	ws, err := m.CreateWorkspace(ctx, &driver.CreateWorkspaceInput{ClientToken: "same"})
	requireNoError(t, err)

	in := scraperInput(ws.Arn)
	in.ClientToken = "same"

	first, err := m.CreateScraper(ctx, in)
	requireNoError(t, err)
	again, err := m.CreateScraper(ctx, in)
	requireNoError(t, err)

	if first.ScraperID != again.ScraperID {
		t.Errorf("a retried CreateScraper made %s and %s", first.ScraperID, again.ScraperID)
	}

	in.ClientToken = strings.Repeat("a", 65)
	_, err = m.CreateScraper(ctx, in)
	assertField(t, err, "clientToken")
}

// TestPageSize checks the maxResults range of every list operation.
func TestPageSize(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	id := createWorkspace(t, m, "pages").WorkspaceID

	for name, list := range map[string]func(page driver.Page) error{
		"workspaces": func(page driver.Page) error { _, _, err := m.ListWorkspaces(ctx, "", page); return err },
		"namespaces": func(page driver.Page) error { _, _, err := m.ListRuleGroupsNamespaces(ctx, id, "", page); return err },
		"detectors":  func(page driver.Page) error { _, _, err := m.ListAnomalyDetectors(ctx, id, "", page); return err },
		"scrapers":   func(page driver.Page) error { _, _, err := m.ListScrapers(ctx, nil, page); return err },
	} {
		t.Run(name, func(t *testing.T) {
			for _, size := range []int32{0, 1, 1000} {
				requireNoError(t, list(driver.Page{MaxResults: size}))
			}

			for _, size := range []int32{-1, 1001} {
				assertField(t, list(driver.Page{MaxResults: size}), "maxResults")
			}
		})
	}
}

func TestCreateWorkspaceAliasSet(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	_, err := m.CreateWorkspace(ctx, &driver.CreateWorkspaceInput{AliasSet: true})
	assertField(t, err, "alias")
	_, err = m.CreateWorkspace(ctx, &driver.CreateWorkspaceInput{})
	requireNoError(t, err)
}

// TestScraperWritesAreSaved checks that a change of a scraper alone makes the
// next incremental save write the service again.
func TestScraperWritesAreSaved(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	ws := createWorkspace(t, m, "generation")

	var id string

	requireNoError(t, snapshottest.MovesOnWrites(m,
		snapshottest.Call{Name: "create", Do: func() error {
			s, err := m.CreateScraper(ctx, scraperInput(ws.Arn))
			if err == nil {
				id = s.ScraperID
			}

			return err
		}},
		snapshottest.Call{Name: "describe", Read: true, Do: func() error { _, err := m.DescribeScraper(ctx, id); return err }},
		snapshottest.Call{Name: "snapshot", Read: true, Do: func() error {
			_, err := snapshottest.Take(ctx, m, snapshot.Options{IncludeBodies: true})
			return err
		}},
		snapshottest.Call{Name: "update", Do: func() error {
			_, err := m.UpdateScraper(ctx, &driver.UpdateScraperInput{ScraperID: id, Alias: "renamed"})
			return err
		}},
		snapshottest.Call{Name: "delete", Do: func() error { _, err := m.DeleteScraper(ctx, id); return err }},
	))
}
