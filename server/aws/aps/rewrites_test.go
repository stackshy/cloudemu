package aps_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsamp "github.com/aws/aws-sdk-go-v2/service/amp"
	amptypes "github.com/aws/aws-sdk-go-v2/service/amp/types"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/aws/aps"
	apssrv "github.com/stackshy/cloudemu/v2/server/aws/aps"
	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

// TestRefusedRequests checks requests that were once taken for valid ones.
func TestRefusedRequests(t *testing.T) {
	m := aps.New(config.NewOptions())
	h := apssrv.New(m)

	ws, err := m.CreateWorkspace(context.Background(), &driver.CreateWorkspaceInput{})
	must(t, err)

	const (
		cloudWatch = `"cloudWatchConfiguration":{"datasetArn":"arn:aws:cloudwatch:us-east-1:123456789012:dataset/default"}`
		kafka      = `"kafkaConfiguration":{"clusterArn":"arn:aws:kafka:us-east-1:123456789012:cluster/k/1"}`
	)

	scraper := func(destination, exporter string) string {
		return `{"scrapeConfiguration":{"configurationBlob":"c2NyYXBlX2NvbmZpZ3M6IFt7am9iX25hbWU6IGthZmthLWV4cG9ydGVyfV0="},` +
			`"source":{"vpcConfiguration":{"subnetIds":["subnet-1"],"securityGroupIds":["sg-1"]}},` +
			`"destination":{` + destination + `},"exporters":[{` + exporter + `}]}`
	}

	policy := `{"policyDocument":"{\"Statement\":{\"Effect\":\"Allow\",\"Principal\":false,\"Action\":123}}"}`
	path := "/workspaces/" + ws.WorkspaceID

	for name, tc := range map[string]struct {
		method, path, body string
		want               int
	}{
		"complete scraper":      {http.MethodPost, "/scrapers", scraper(cloudWatch, kafka), http.StatusAccepted},
		"empty amp member":      {http.MethodPost, "/scrapers", scraper(`"ampConfiguration":{},`+cloudWatch, kafka), http.StatusBadRequest},
		"empty search member":   {http.MethodPost, "/scrapers", scraper(cloudWatch, `"openSearchConfiguration":{},`+kafka), http.StatusBadRequest},
		"no page size":          {http.MethodGet, "/workspaces", "", http.StatusOK},
		"empty page size":       {http.MethodGet, "/workspaces?maxResults=", "", http.StatusBadRequest},
		"bad detector alias":    {http.MethodGet, path + "/anomalydetectors?alias=!", "", http.StatusBadRequest},
		"policy element types":  {http.MethodPut, path + "/policy", policy, http.StatusBadRequest},
		"empty tag key":         {http.MethodPost, "/tags/" + ws.Arn, `{"tags":{"":"v"}}`, http.StatusBadRequest},
		"empty filter value":    {http.MethodGet, "/scrapers?alias=", "", http.StatusBadRequest},
		"empty label set entry": {http.MethodPatch, path + "/configuration", `{"limitsPerLabelSet":[{}]}`, http.StatusBadRequest},
		"empty scraper alias": {
			http.MethodPost, "/scrapers", `{"alias":"",` + strings.TrimPrefix(scraper(cloudWatch, kafka), "{"), http.StatusBadRequest,
		},
		"unused detector alias": {http.MethodGet, path + "/anomalydetectors?alias=none", "", http.StatusOK},
	} {
		t.Run(name, func(t *testing.T) {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)))

			if w.Code != tc.want {
				t.Fatalf("status %d, want %d: %s", w.Code, tc.want, w.Body)
			}

			if tc.want == http.StatusBadRequest && !strings.Contains(w.Body.String(), "FIELD_VALIDATION_FAILED") {
				t.Fatalf("body = %s", w.Body)
			}
		})
	}
}

func TestSDKPolicyRetryAfterANewerWrite(t *testing.T) {
	const document = `{"Statement":{"Effect":"Allow","Principal":"*","Action":"aps:QueryMetrics","Resource":"*"}}`

	ctx := context.Background()
	c := newClient(t)
	ws := newWorkspace(t, c)

	put := func(token string) (*awsamp.PutResourcePolicyOutput, error) {
		return c.PutResourcePolicy(ctx, &awsamp.PutResourcePolicyInput{
			WorkspaceId: ws.WorkspaceId, PolicyDocument: aws.String(document), ClientToken: aws.String(token),
		})
	}

	_, err := put("first")
	must(t, err)
	newer, err := put("second")
	must(t, err)

	_, err = put("first")
	wantCode(t, err, driver.ExConflict, http.StatusConflict)

	got, err := c.DescribeResourcePolicy(ctx, &awsamp.DescribeResourcePolicyInput{WorkspaceId: ws.WorkspaceId})
	must(t, err)

	if aws.ToString(got.RevisionId) != aws.ToString(newer.RevisionId) {
		t.Fatalf("revision %s, want %s", aws.ToString(got.RevisionId), aws.ToString(newer.RevisionId))
	}
}

// TestSettlingOverHTTP covers the answers that depend on async settling.
func TestSettlingOverHTTP(t *testing.T) {
	const scraperLog = `{"loggingDestination":{"cloudWatchLogs":{"logGroupArn":"arn:aws:logs:us-east-1:123456789012:log-group:/aps/s:*"}}}`

	ctx := context.Background()
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	m := aps.New(config.NewOptions(config.WithClock(clock), config.WithAsyncSettle()))
	h := apssrv.New(m)

	do := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))

		return w
	}

	ws, err := m.CreateWorkspace(ctx, &driver.CreateWorkspaceInput{})
	must(t, err)
	clock.Advance(time.Hour)

	s, err := m.CreateScraper(ctx, &driver.CreateScraperInput{
		ConfigurationBlob: "c2NyYXBlX2NvbmZpZ3M6IFt7am9iX25hbWU6IGp9XQ==",
		Source:            driver.ScraperSource{VPC: &driver.VPCSource{SubnetIDs: []string{"subnet-1"}, SecurityGroupIDs: []string{"sg-1"}}},
		Destination:       driver.ScraperDestination{AMP: &driver.AMPDestination{WorkspaceArn: ws.Arn}},
	})
	must(t, err)
	clock.Advance(time.Hour)

	namespace := "/workspaces/" + ws.WorkspaceID + "/rulegroupsnamespaces/ns"
	rules := `{"data":"Z3JvdXBzOgogIC0gbmFtZTogZwogICAgcnVsZXM6CiAgICAgIC0gcmVjb3JkOiB1cDpzdW0KICAgICAgICBleHByOiBzdW0odXApCg=="}`

	for _, want := range []string{driver.StatusCreating, driver.StatusUpdating} {
		var got struct {
			Status struct {
				StatusCode string `json:"statusCode"`
			} `json:"status"`
		}

		w := do(http.MethodPut, namespace, rules)
		must(t, json.Unmarshal(w.Body.Bytes(), &got))

		if w.Code != http.StatusAccepted || got.Status.StatusCode != want {
			t.Errorf("put namespace = %d %s, want 202 and %s", w.Code, w.Body, want)
		}
	}

	logging := "/scrapers/" + s.ScraperID + "/logging-configuration"

	if w := do(http.MethodPut, logging, scraperLog); w.Code != http.StatusAccepted {
		t.Fatalf("create scraper logging = %d %s", w.Code, w.Body)
	}

	if w := do(http.MethodPut, logging, scraperLog); w.Code != http.StatusConflict {
		t.Errorf("update of settling scraper logging = %d %s", w.Code, w.Body)
	}

	if w := do(http.MethodDelete, logging, ""); w.Code != http.StatusConflict {
		t.Errorf("delete of settling scraper logging = %d %s", w.Code, w.Body)
	}
}

// TestSDKRefusedInput covers input that only AWS once refused.
func TestSDKRefusedInput(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)
	ws := newWorkspace(t, c)

	create := func(change func(*awsamp.CreateScraperInput)) (*awsamp.CreateScraperOutput, error) {
		in := &awsamp.CreateScraperInput{
			ScrapeConfiguration: &amptypes.ScrapeConfigurationMemberConfigurationBlob{Value: []byte(testScrape)},
			Source: &amptypes.SourceMemberEksConfiguration{Value: amptypes.EksConfiguration{
				ClusterArn: aws.String("arn:aws:eks:us-east-1:123456789012:cluster/c"), SubnetIds: []string{"subnet-1"},
			}},
			Destination: &amptypes.DestinationMemberAmpConfiguration{Value: amptypes.AmpConfiguration{WorkspaceArn: ws.Arn}},
		}
		change(in)

		return c.CreateScraper(ctx, in)
	}

	s, err := create(func(*awsamp.CreateScraperInput) {})
	must(t, err)

	source := func(cluster string, groups []string) func(*awsamp.CreateScraperInput) {
		return func(in *awsamp.CreateScraperInput) {
			in.Source = &amptypes.SourceMemberEksConfiguration{Value: amptypes.EksConfiguration{
				ClusterArn: aws.String(cluster), SubnetIds: []string{"subnet-1"}, SecurityGroupIds: groups,
			}}
		}
	}

	policy := func(statement string) error {
		_, err := c.PutResourcePolicy(ctx, &awsamp.PutResourcePolicyInput{
			WorkspaceId: ws.WorkspaceId, PolicyDocument: aws.String(`{"Statement":{"Effect":"Allow","Principal":"*",` + statement + `}}`),
		})

		return err
	}

	for name, call := range map[string]func() error{
		"alias filter": func() error {
			_, err := c.ListAnomalyDetectors(ctx, &awsamp.ListAnomalyDetectorsInput{WorkspaceId: ws.WorkspaceId, Alias: aws.String("!")})
			return err
		},
		"tag key": func() error {
			_, err := c.TagResource(ctx, &awsamp.TagResourceInput{ResourceArn: s.Arn, Tags: map[string]string{"": "v"}})
			return err
		},
		"scraper filter": func() error {
			_, err := c.ListScrapers(ctx, &awsamp.ListScrapersInput{Filters: map[string][]string{"alias": {""}}})
			return err
		},
		"scraper alias": func() error {
			_, err := c.UpdateScraper(ctx, &awsamp.UpdateScraperInput{ScraperId: s.ScraperId, Alias: aws.String("")})
			return err
		},
		"cluster region": func() error {
			_, err := create(source("arn:aws:eks:eu-west-1:123456789012:cluster/c", nil))
			return err
		},
		"no security groups": func() error {
			_, err := create(source("arn:aws:eks:us-east-1:123456789012:cluster/c", []string{}))
			return err
		},
		"discovery section": func() error {
			_, err := create(func(in *awsamp.CreateScraperInput) {
				in.ScrapeConfiguration = &amptypes.ScrapeConfigurationMemberConfigurationBlob{
					Value: []byte("scrape_configs:\n  - job_name: j\n    kubernetes_sd_configs: true\n"),
				}
			})
			return err
		},
		"policy resource": func() error { return policy(`"Action":"aps:*","Resource":false`) },
		"policy actions":  func() error { return policy(`"Action":"aps:*","NotAction":"aps:*","Resource":"*"`) },
	} {
		t.Run(name, func(t *testing.T) {
			err := call()
			wantCode(t, err, driver.ExValidation, http.StatusBadRequest)

			var invalid *amptypes.ValidationException
			if !errors.As(err, &invalid) || invalid.Reason != amptypes.ValidationExceptionReasonFieldValidationFailed || len(invalid.FieldList) != 1 {
				t.Fatalf("error = %+v, want one invalid field", err)
			}
		})
	}
}

// TestSDKEmptyLabelSetLimit checks that a limit whose members are both present but
// empty is stored and read back as it was sent.
func TestSDKEmptyLabelSetLimit(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)
	id := newWorkspace(t, c).WorkspaceId

	update, err := c.UpdateWorkspaceConfiguration(ctx, &awsamp.UpdateWorkspaceConfigurationInput{
		WorkspaceId:       id,
		LimitsPerLabelSet: []amptypes.LimitsPerLabelSet{{LabelSet: map[string]string{}, Limits: &amptypes.LimitsPerLabelSetEntry{}}},
	})
	must(t, err)
	wantStatus(t, "UpdateWorkspaceConfiguration", update.ResultMetadata, http.StatusAccepted)

	got, err := c.DescribeWorkspaceConfiguration(ctx, &awsamp.DescribeWorkspaceConfigurationInput{WorkspaceId: id})
	must(t, err)

	limits := got.WorkspaceConfiguration.LimitsPerLabelSet
	if len(limits) != 1 {
		t.Fatalf("limits = %+v, want one entry", limits)
	}

	if l := limits[0]; l.LabelSet == nil || len(l.LabelSet) != 0 || l.Limits == nil || l.Limits.MaxSeries != nil {
		t.Fatalf("entry = %+v, want an empty label set and limits without maxSeries", l)
	}
}

// TestSDKUpdateRetry checks that retrying an update does not undo a later one.
func TestSDKUpdateRetry(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)
	id := newWorkspace(t, c).WorkspaceId

	detector, err := c.CreateAnomalyDetector(ctx, &awsamp.CreateAnomalyDetectorInput{
		WorkspaceId: id, Alias: aws.String("d"), Configuration: forest("avg(up)"),
	})
	must(t, err)

	destinations := func(threshold int64) []amptypes.LoggingDestination {
		return []amptypes.LoggingDestination{{
			CloudWatchLogs: &amptypes.CloudWatchLogDestination{LogGroupArn: aws.String(testLogGroup)},
			Filters:        &amptypes.LoggingFilter{QspThreshold: aws.Int64(threshold)},
		}}
	}

	_, err = c.CreateQueryLoggingConfiguration(ctx, &awsamp.CreateQueryLoggingConfigurationInput{
		WorkspaceId: id, Destinations: destinations(1),
	})
	must(t, err)

	update := func(token string, days int32, query string) {
		t.Helper()

		_, err := c.UpdateWorkspaceConfiguration(ctx, &awsamp.UpdateWorkspaceConfigurationInput{
			WorkspaceId: id, RetentionPeriodInDays: aws.Int32(days), ClientToken: aws.String(token),
		})
		must(t, err)
		_, err = c.UpdateQueryLoggingConfiguration(ctx, &awsamp.UpdateQueryLoggingConfigurationInput{
			WorkspaceId: id, Destinations: destinations(int64(days)), ClientToken: aws.String(token),
		})
		must(t, err)
		_, err = c.PutAnomalyDetector(ctx, &awsamp.PutAnomalyDetectorInput{
			WorkspaceId: id, AnomalyDetectorId: detector.AnomalyDetectorId, Configuration: forest(query), ClientToken: aws.String(token),
		})
		must(t, err)
	}

	update("a", 30, "avg(up)")
	update("b", 60, "sum(up)")
	update("a", 30, "avg(up)")

	cfg, err := c.DescribeWorkspaceConfiguration(ctx, &awsamp.DescribeWorkspaceConfigurationInput{WorkspaceId: id})
	must(t, err)
	logging, err := c.DescribeQueryLoggingConfiguration(ctx, &awsamp.DescribeQueryLoggingConfigurationInput{WorkspaceId: id})
	must(t, err)
	got, err := c.DescribeAnomalyDetector(ctx, &awsamp.DescribeAnomalyDetectorInput{
		WorkspaceId: id, AnomalyDetectorId: detector.AnomalyDetectorId,
	})
	must(t, err)

	if days := aws.ToInt32(cfg.WorkspaceConfiguration.RetentionPeriodInDays); days != 60 {
		t.Errorf("retention = %d, want 60", days)
	}

	if n := aws.ToInt64(logging.QueryLoggingConfiguration.Destinations[0].Filters.QspThreshold); n != 60 {
		t.Errorf("threshold = %d, want 60", n)
	}

	config, ok := got.AnomalyDetector.Configuration.(*amptypes.AnomalyDetectorConfigurationMemberRandomCutForest)
	if !ok || aws.ToString(config.Value.Query) != "sum(up)" {
		t.Errorf("configuration = %+v, want the query sum(up)", got.AnomalyDetector.Configuration)
	}
}

func forest(query string) amptypes.AnomalyDetectorConfiguration {
	return &amptypes.AnomalyDetectorConfigurationMemberRandomCutForest{
		Value: amptypes.RandomCutForestConfiguration{Query: aws.String(query)},
	}
}
