package aps_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsamp "github.com/aws/aws-sdk-go-v2/service/amp"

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
		if w := do(http.MethodPut, namespace, rules); !strings.Contains(w.Body.String(), want) {
			t.Errorf("put namespace = %d %s, want %s", w.Code, w.Body, want)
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
