package aps_test

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/aws/aps"
	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

// settlingMock returns a mock with async settling on, its clock, and an ACTIVE
// workspace.
func settlingMock(t *testing.T) (*aps.Mock, *config.FakeClock, *driver.Workspace) {
	t.Helper()

	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	m := aps.New(config.NewOptions(config.WithClock(clock), config.WithAsyncSettle()))
	ws := createWorkspace(t, m, "settle")

	clock.Advance(time.Hour)

	return m, clock, ws
}

// TestReplacingAtTheCreationTime checks that a write that replaces a resource
// shows as UPDATING even when the clock has not moved since the create.
func TestReplacingAtTheCreationTime(t *testing.T) {
	ctx := context.Background()
	m, _, ws := settlingMock(t)
	id := ws.WorkspaceID

	detector, err := m.CreateAnomalyDetector(ctx, detectorInput(id))
	requireNoError(t, err)
	_, err = m.CreateLoggingConfiguration(ctx, id, logGroup)
	requireNoError(t, err)
	_, err = m.CreateQueryLoggingConfiguration(ctx, queryLogging(id, 1))
	requireNoError(t, err)

	put := map[string]func() string{
		"namespace": func() string {
			ns, err := m.PutRuleGroupsNamespace(ctx, &driver.RuleGroupsNamespaceInput{WorkspaceID: id, Name: "ns", Data: b64(validRules)})
			requireNoError(t, err)

			return ns.Status
		},
		"alert manager": func() string {
			am, err := m.PutAlertManagerDefinition(ctx, id, b64(receiver("")))
			requireNoError(t, err)

			return am.Status
		},
		"policy": func() string {
			p, err := m.PutResourcePolicy(ctx, &driver.PutResourcePolicyInput{WorkspaceID: id, Document: policyJSON})
			requireNoError(t, err)

			return p.Status
		},
	}
	for name, write := range put {
		first, second := write(), write()
		if first != driver.StatusCreating || second != driver.StatusUpdating {
			t.Errorf("%s: %s, then %s, want CREATING, then UPDATING", name, first, second)
		}
	}

	d, err := m.PutAnomalyDetector(ctx, &driver.PutAnomalyDetectorInput{
		AnomalyDetectorSettings: detectorInput(id).AnomalyDetectorSettings, WorkspaceID: id, DetectorID: detector.DetectorID,
	})
	requireNoError(t, err)
	lg, err := m.UpdateLoggingConfiguration(ctx, id, logGroup)
	requireNoError(t, err)
	ql, err := m.UpdateQueryLoggingConfiguration(ctx, queryLogging(id, 2))
	requireNoError(t, err)

	for name, status := range map[string]string{"detector": d.Status, "logging": lg.Status, "query logging": ql.Status} {
		if status != driver.StatusUpdating {
			t.Errorf("%s: %s, want UPDATING", name, status)
		}
	}
}

func TestScraperLoggingSettles(t *testing.T) {
	ctx := context.Background()
	m, clock, ws := settlingMock(t)

	s, err := m.CreateScraper(ctx, scraperInput(ws.Arn))
	requireNoError(t, err)
	clock.Advance(time.Hour)

	set := func() error {
		_, err := m.UpdateScraperLoggingConfiguration(ctx,
			&driver.UpdateScraperLoggingConfigurationInput{ScraperID: s.ScraperID, LogGroupArn: logGroup})

		return err
	}

	requireNoError(t, set())
	assertException(t, set(), driver.ExConflict)
	assertException(t, m.DeleteScraperLoggingConfiguration(ctx, s.ScraperID), driver.ExConflict)

	clock.Advance(time.Hour)
	requireNoError(t, set())
	assertException(t, set(), driver.ExConflict)
	clock.Advance(time.Hour)
	requireNoError(t, m.DeleteScraperLoggingConfiguration(ctx, s.ScraperID))

	// Deleting the scraper does not wait for its logging configuration.
	requireNoError(t, set())
	_, err = m.DeleteScraper(ctx, s.ScraperID)
	requireNoError(t, err)
}

// TestPolicyRetryDoesNotUndoANewerWrite retries a put after another one.
func TestPolicyRetryDoesNotUndoANewerWrite(t *testing.T) {
	const newerPolicy = `{"Statement":{"Effect":"Deny","Principal":"*","Action":"aps:*","Resource":"*"}}`

	ctx := context.Background()
	m := newMock()
	id := createWorkspace(t, m, "w").WorkspaceID
	first := &driver.PutResourcePolicyInput{WorkspaceID: id, Document: policyJSON, ClientToken: "first"}

	p, err := m.PutResourcePolicy(ctx, first)
	requireNoError(t, err)

	replay, err := m.PutResourcePolicy(ctx, first)
	requireNoError(t, err)

	if replay.RevisionID != p.RevisionID {
		t.Fatalf("a retry returned revision %s, want %s", replay.RevisionID, p.RevisionID)
	}

	newer, err := m.PutResourcePolicy(ctx, &driver.PutResourcePolicyInput{WorkspaceID: id, Document: newerPolicy, ClientToken: "second"})
	requireNoError(t, err)

	_, err = m.PutResourcePolicy(ctx, first)
	assertException(t, err, driver.ExConflict)

	got, err := m.DescribeResourcePolicy(ctx, id)
	requireNoError(t, err)

	if got.RevisionID != newer.RevisionID || got.Document != newerPolicy {
		t.Errorf("policy = %+v, want the newer one %+v", got, newer)
	}
}

// TestTokenOfAReplacedResource checks that a token keeps to the resource it
// created, and does not stand for one that has its place now.
func TestTokenOfAReplacedResource(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	id := createWorkspace(t, m, "w").WorkspaceID

	for name, res := range tokenResources(ctx, m, id) {
		t.Run(name, func(t *testing.T) {
			requireNoError(t, res.create("one"))
			requireNoError(t, res.remove())
			requireNoError(t, res.create("two"))
			requireNoError(t, res.create("two"))
			assertException(t, res.create("one"), driver.ExConflict)
		})
	}
}

// TestDeleteKeepsTheTokenOfAConcurrentCreate checks that a delete does not drop
// the token of a create that takes the free place while the delete returns.
func TestDeleteKeepsTheTokenOfAConcurrentCreate(t *testing.T) {
	const rounds = 10000

	ctx := context.Background()
	m := newMock()
	id := createWorkspace(t, m, "w").WorkspaceID

	for name, res := range tokenResources(ctx, m, id) {
		t.Run(name, func(t *testing.T) {
			requireNoError(t, res.create("start"))

			for i := range rounds {
				token := "t" + strconv.Itoa(i)
				removed := make(chan error, 1)

				go func() { removed <- res.remove() }()

				for res.create(token) != nil {
				}

				requireNoError(t, <-removed)

				if err := res.create(token); err != nil {
					t.Fatalf("round %d: the retry of a create that succeeded: %v", i, err)
				}
			}
		})
	}
}

type tokenResource struct {
	create func(token string) error
	remove func() error
}

// tokenResources are the resources with one place under a workspace whose create
// takes a client token.
func tokenResources(ctx context.Context, m *aps.Mock, id string) map[string]tokenResource {
	return map[string]tokenResource{
		"query logging": {
			create: func(token string) error {
				in := queryLogging(id, 1)
				in.ClientToken = token
				_, err := m.CreateQueryLoggingConfiguration(ctx, in)

				return err
			},
			remove: func() error { return m.DeleteQueryLoggingConfiguration(ctx, id) },
		},
		"namespace": {
			create: func(token string) error {
				_, err := m.CreateRuleGroupsNamespace(ctx, &driver.RuleGroupsNamespaceInput{
					WorkspaceID: id, Name: "ns", Data: b64(validRules), ClientToken: token,
				})

				return err
			},
			remove: func() error { return m.DeleteRuleGroupsNamespace(ctx, id, "ns") },
		},
	}
}

func TestPolicyElementForms(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	id := createWorkspace(t, m, "w").WorkspaceID

	put := func(elements string) error {
		_, err := m.PutResourcePolicy(ctx, &driver.PutResourcePolicyInput{
			WorkspaceID: id, Document: `{"Statement":{"Effect":"Allow",` + elements + `,"Resource":"*"}}`,
		})

		return err
	}

	for _, principal := range []string{`"*"`, `{"AWS":"*"}`, `{"AWS":["1","2"],"Service":"x.amazonaws.com"}`} {
		requireNoError(t, put(`"Action":"aps:QueryMetrics","Principal":`+principal))
		requireNoError(t, put(`"Action":"aps:QueryMetrics","NotPrincipal":`+principal))
	}

	for _, action := range []string{`"aps:QueryMetrics"`, `["aps:QueryMetrics","aps:GetLabels"]`} {
		requireNoError(t, put(`"Principal":"*","Action":`+action))
		requireNoError(t, put(`"Principal":"*","NotAction":`+action))
	}

	for _, principal := range []string{`false`, `"me"`, `{}`, `[]`, `{"AWS":1}`, `{"AWS":[]}`, `{"AWS":null}`, `{"Who":"*"}`, `null`} {
		assertException(t, put(`"Action":"aps:QueryMetrics","Principal":`+principal), driver.ExValidation)
		assertException(t, put(`"Action":"aps:QueryMetrics","NotPrincipal":`+principal), driver.ExValidation)
	}

	for _, action := range []string{`123`, `""`, `[]`, `[1]`, `[null]`, `{}`, `null`} {
		assertException(t, put(`"Principal":"*","Action":`+action), driver.ExValidation)
		assertException(t, put(`"Principal":"*","NotAction":`+action), driver.ExValidation)
	}
}

func TestListAnomalyDetectorsAlias(t *testing.T) {
	m := newMock()
	id := createWorkspace(t, m, "w").WorkspaceID

	_, _, err := m.ListAnomalyDetectors(context.Background(), id, "!", driver.Page{})
	assertException(t, err, driver.ExValidation)

	for _, alias := range []string{"", "none"} {
		_, _, err = m.ListAnomalyDetectors(context.Background(), id, alias, driver.Page{})
		requireNoError(t, err)
	}
}

// TestEmptyUnionMembers checks that a member that is set but empty counts as
// one.
func TestEmptyUnionMembers(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	ws := createWorkspace(t, m, "dest")
	kafka := driver.ScraperExporter{Kafka: &driver.KafkaExporter{ClusterArn: kafkaARN}}

	in := scraperInput(ws.Arn)
	in.Destination = driver.ScraperDestination{
		AMP: &driver.AMPDestination{}, CloudWatch: &driver.CloudWatchDestination{DatasetArn: datasetARN},
	}
	_, err := m.CreateScraper(ctx, in)
	assertField(t, err, "destination")

	in = scraperInput(ws.Arn)
	in.Exporters = []driver.ScraperExporter{kafka}
	in.Exporters[0].OpenSearch = &driver.OpenSearchExporter{}
	_, err = m.CreateScraper(ctx, in)
	assertField(t, err, "exporters")
}
