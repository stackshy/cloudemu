package aps_test

import (
	"context"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

// TestUpdateRetryDoesNotUndoALaterUpdate runs each update with token a, then
// with token b, then retries the first.
func TestUpdateRetryDoesNotUndoALaterUpdate(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	ws := createWorkspace(t, m, "w")
	id := ws.WorkspaceID

	detector, err := m.CreateAnomalyDetector(ctx, detectorInput(id))
	requireNoError(t, err)
	_, err = m.CreateLoggingConfiguration(ctx, id, logGroup)
	requireNoError(t, err)
	_, err = m.CreateQueryLoggingConfiguration(ctx, queryLogging(id, 1))
	requireNoError(t, err)
	scraper, err := m.CreateScraper(ctx, scraperInput(ws.Arn))
	requireNoError(t, err)

	group := func(n int) string { return strings.Replace(logGroup, "/aps/q", "/aps/q"+strconv.Itoa(n), 1) }
	rules := func(n int) string { return b64(fmt.Sprintf("groups:\n  - name: g%d\n", n)) }
	alerts := func(n int) string { return b64(receiver("") + fmt.Sprintf("# %d\n", n)) }

	for name, res := range map[string]struct {
		update func(ctx context.Context, n int) error
		read   func() (any, error)
		want   any
	}{
		"detector": {
			func(ctx context.Context, n int) error {
				in := &driver.PutAnomalyDetectorInput{
					AnomalyDetectorSettings: detectorInput(id).AnomalyDetectorSettings, WorkspaceID: id, DetectorID: detector.DetectorID,
				}
				in.EvaluationIntervalInSeconds = ptr(int32(30 * n))
				_, err := m.PutAnomalyDetector(ctx, in)

				return err
			},
			func() (any, error) {
				d, err := m.DescribeAnomalyDetector(ctx, id, detector.DetectorID)

				return d.EvaluationIntervalInSeconds, err
			}, int32(60),
		},
		"query logging": {
			func(ctx context.Context, n int) error {
				_, err := m.UpdateQueryLoggingConfiguration(ctx, queryLogging(id, int64(n)))

				return err
			},
			func() (any, error) {
				q, err := m.DescribeQueryLoggingConfiguration(ctx, id)

				return *q.Destinations[0].QSPThreshold, err
			}, int64(2),
		},
		"workspace configuration": {
			func(ctx context.Context, n int) error {
				_, err := m.UpdateWorkspaceConfiguration(ctx,
					&driver.UpdateWorkspaceConfigurationInput{WorkspaceID: id, RetentionPeriodInDays: ptr(int32(n))})

				return err
			},
			func() (any, error) {
				c, err := m.DescribeWorkspaceConfiguration(ctx, id)

				return c.RetentionPeriodInDays, err
			}, int32(2),
		},
		"logging": {
			func(ctx context.Context, n int) error {
				_, err := m.UpdateLoggingConfiguration(ctx, id, group(n))

				return err
			},
			func() (any, error) {
				l, err := m.DescribeLoggingConfiguration(ctx, id)

				return l.LogGroupArn, err
			}, group(2),
		},
		"alias": {
			func(ctx context.Context, n int) error { return m.UpdateWorkspaceAlias(ctx, id, strconv.Itoa(n)) },
			func() (any, error) {
				w, err := m.DescribeWorkspace(ctx, id)

				return w.Alias, err
			}, "2",
		},
		"namespace": {
			func(ctx context.Context, n int) error {
				_, err := m.PutRuleGroupsNamespace(ctx, &driver.RuleGroupsNamespaceInput{WorkspaceID: id, Name: "ns", Data: rules(n)})

				return err
			},
			func() (any, error) {
				ns, err := m.DescribeRuleGroupsNamespace(ctx, id, "ns")

				return ns.Data, err
			}, rules(2),
		},
		"alert manager": {
			func(ctx context.Context, n int) error {
				_, err := m.PutAlertManagerDefinition(ctx, id, alerts(n))

				return err
			},
			func() (any, error) {
				a, err := m.DescribeAlertManagerDefinition(ctx, id)

				return a.Data, err
			}, alerts(2),
		},
		"scraper": {
			func(ctx context.Context, n int) error {
				_, err := m.UpdateScraper(ctx, &driver.UpdateScraperInput{ScraperID: scraper.ScraperID, Alias: strconv.Itoa(n)})

				return err
			},
			func() (any, error) {
				s, err := m.DescribeScraper(ctx, scraper.ScraperID)

				return s.Alias, err
			}, "2",
		},
	} {
		t.Run(name, func(t *testing.T) {
			first, second := driver.WithClientToken(ctx, "a"), driver.WithClientToken(ctx, "b")

			requireNoError(t, res.update(first, 1))
			requireNoError(t, res.update(second, 2))
			requireNoError(t, res.update(first, 1))

			got, err := res.read()
			requireNoError(t, err)

			if got != res.want {
				t.Fatalf("after the retry = %v, want %v", got, res.want)
			}
		})
	}
}

// TestPolicyRetryAfterDeleteKeepsANewPolicy races the retry of a put whose
// policy was deleted with another put. Whatever the order, the other put is the
// last accepted write.
func TestPolicyRetryAfterDeleteKeepsANewPolicy(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	id := createWorkspace(t, m, "w").WorkspaceID

	first := &driver.PutResourcePolicyInput{WorkspaceID: id, Document: policyJSON, ClientToken: "t"}

	_, err := m.PutResourcePolicy(ctx, first)
	requireNoError(t, err)

	for i := range 20000 {
		requireNoError(t, m.DeleteResourcePolicy(ctx, id, ""))

		var (
			ready   atomic.Bool
			retried = make(chan struct{})
		)

		go func() {
			defer close(retried)

			ready.Store(true)

			_, _ = m.PutResourcePolicy(ctx, first)
		}()

		for !ready.Load() {
			runtime.Gosched()
		}

		newer, err := m.PutResourcePolicy(ctx, &driver.PutResourcePolicyInput{WorkspaceID: id, Document: policyJSONV2})
		requireNoError(t, err)
		<-retried

		got, err := m.DescribeResourcePolicy(ctx, id)
		requireNoError(t, err)

		if got.RevisionID != newer.RevisionID {
			t.Fatalf("round %d: the retry replaced a newer policy", i)
		}
	}
}

func TestPolicyResourceAndPairs(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	id := createWorkspace(t, m, "w").WorkspaceID

	put := func(elements string) error {
		_, err := m.PutResourcePolicy(ctx, &driver.PutResourcePolicyInput{
			WorkspaceID: id, Document: `{"Statement":{"Effect":"Allow",` + elements + `}}`,
		})

		return err
	}

	const who, what = `"Principal":"*",`, `"Action":"aps:*",`

	for _, ok := range []string{`"Resource":"*"`, `"Resource":["a","b"]`, `"NotResource":"*"`} {
		requireNoError(t, put(who+what+ok))
	}

	for _, bad := range []string{
		who + what + `"Resource":false`, who + what + `"NotResource":[1]`, who + what + `"Resource":"*","NotResource":"*"`,
		who + what + `"NotAction":"aps:*","Resource":"*"`, who + what + `"NotPrincipal":"*","Resource":"*"`,
	} {
		assertException(t, put(bad), driver.ExValidation)
	}
}

func TestTagLimits(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	ws := createWorkspace(t, m, "w")
	scraper, err := m.CreateScraper(ctx, scraperInput(ws.Arn))
	requireNoError(t, err)

	many := map[string]string{}
	for i := range 51 {
		many[strconv.Itoa(i)] = "v"
	}

	bad := map[string]map[string]string{
		"empty key": {"": "v"}, "long key": {strings.Repeat("k", 129): "v"}, "key characters": {"a*b": "v"},
		"long value": {"k": strings.Repeat("v", 257)}, "value characters": {"k": "<v>"}, "51 tags": many,
	}

	for name, tags := range bad {
		t.Run(name, func(t *testing.T) {
			_, err := m.CreateWorkspace(ctx, &driver.CreateWorkspaceInput{Tags: tags})
			assertField(t, err, "tags")

			d := detectorInput(ws.WorkspaceID)
			d.Tags = tags
			_, err = m.CreateAnomalyDetector(ctx, d)
			assertField(t, err, "tags")

			_, err = m.CreateRuleGroupsNamespace(ctx,
				&driver.RuleGroupsNamespaceInput{WorkspaceID: ws.WorkspaceID, Name: "ns", Data: b64(validRules), Tags: tags})
			assertField(t, err, "tags")

			s := scraperInput(ws.Arn)
			s.Tags = tags
			_, err = m.CreateScraper(ctx, s)
			assertField(t, err, "tags")

			assertField(t, m.TagResource(ctx, scraper.Arn, tags), "tags")
		})
	}

	assertField(t, m.TagResource(ctx, scraper.Arn, map[string]string{"aws:x": "v"}), "tags")

	// 50 more on top of the one from the create are too many.
	delete(many, "0")
	assertField(t, m.TagResource(ctx, scraper.Arn, many), "tags")

	tags, err := m.ListTagsForResource(ctx, scraper.Arn)
	requireNoError(t, err)

	if len(tags) != 1 {
		t.Fatalf("refused requests changed the tags: %v", tags)
	}

	requireNoError(t, m.TagResource(ctx, scraper.Arn, map[string]string{strings.Repeat("é", 128): "a b/c=d+e@f"}))
}

func TestDetectorLengthsCountCharacters(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	id := createWorkspace(t, m, "w").WorkspaceID

	create := func(label, query string) error {
		in := detectorInput(id)
		in.Labels = map[string]string{"l": label}
		in.Configuration.Query = `sum(up{l="` + query + `"})`
		_, err := m.CreateAnomalyDetector(ctx, in)

		return err
	}

	requireNoError(t, create(strings.Repeat("é", 7168), strings.Repeat("é", 8000)))
	assertException(t, create(strings.Repeat("é", 7169), ""), driver.ExValidation)
	assertException(t, create("v", strings.Repeat("é", 8192)), driver.ExValidation)
}

func TestRecordingRuleZeroDurations(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	id := createWorkspace(t, m, "w").WorkspaceID

	put := func(line string) error {
		_, err := m.PutRuleGroupsNamespace(ctx, &driver.RuleGroupsNamespaceInput{
			WorkspaceID: id, Name: "ns",
			Data: b64("groups:\n  - name: g\n    rules:\n      - record: r\n        expr: up\n        " + line + "\n"),
		})

		return err
	}

	for _, ok := range []string{"for: 0s", "for: 0", "keep_firing_for: 0s"} {
		requireNoError(t, put(ok))
	}

	for _, bad := range []string{"for: 1m", "for: soon", "keep_firing_for: 1s"} {
		assertException(t, put(bad), driver.ExValidation)
	}
}

func TestListScrapersFilterValues(t *testing.T) {
	m := newMock()

	list := func(values ...string) error {
		_, _, err := m.ListScrapers(context.Background(), map[string][]string{"alias": values}, driver.Page{})

		return err
	}

	twenty := strings.Split(strings.Repeat("a,", 19)+"a", ",")

	requireNoError(t, list(twenty...))
	requireNoError(t, list(strings.Repeat("a", 256)))

	for _, values := range [][]string{{}, {""}, append(twenty, "a"), {strings.Repeat("a", 257)}} {
		assertField(t, list(values...), "filters")
	}
}

func TestScraperInputBounds(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	ws := createWorkspace(t, m, "w")

	for name, change := range map[string]func(*driver.CreateScraperInput){
		"cluster region": func(in *driver.CreateScraperInput) {
			in.Source.EKS.ClusterArn = strings.Replace(eksCluster, "us-east-1", "eu-west-1", 1)
		},
		"workspace region": func(in *driver.CreateScraperInput) {
			in.Destination.AMP.WorkspaceArn = strings.Replace(ws.Arn, "us-east-1", "eu-west-1", 1)
		},
		"empty groups": func(in *driver.CreateScraperInput) { in.Source.EKS.SecurityGroupIDs = []string{} },
		"long subnet": func(in *driver.CreateScraperInput) {
			in.Source.EKS.SubnetIDs = []string{"subnet-" + strings.Repeat("a", 249)}
		},
		"long group": func(in *driver.CreateScraperInput) {
			in.Source.EKS.SecurityGroupIDs = []string{"sg-" + strings.Repeat("a", 253)}
		},
		"empty alias": func(in *driver.CreateScraperInput) { in.Alias, in.AliasSet = "", true },
	} {
		t.Run(name, func(t *testing.T) {
			in := scraperInput(ws.Arn)
			change(in)

			_, err := m.CreateScraper(ctx, in)
			assertException(t, err, driver.ExValidation)
		})
	}

	in := scraperInput(ws.Arn)
	in.Source.EKS.SecurityGroupIDs = nil
	in.Source.EKS.SubnetIDs = []string{"subnet-" + strings.Repeat("a", 248)}
	s, err := m.CreateScraper(ctx, in)
	requireNoError(t, err)

	_, err = m.UpdateScraper(ctx, &driver.UpdateScraperInput{ScraperID: s.ScraperID, AliasSet: true})
	assertField(t, err, "alias")
	_, err = m.UpdateScraper(ctx, &driver.UpdateScraperInput{ScraperID: s.ScraperID, Destination: &driver.ScraperDestination{
		AMP: &driver.AMPDestination{WorkspaceArn: strings.Replace(ws.Arn, "us-east-1", "eu-west-1", 1)},
	}})
	assertField(t, err, "workspaceArn")
}
