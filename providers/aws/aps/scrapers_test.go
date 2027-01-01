package aps_test

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

const (
	eksCluster  = "arn:aws:eks:us-east-1:123456789012:cluster/prod"
	kafkaARN    = "arn:aws:kafka:us-east-1:123456789012:cluster/k/1"
	searchARN   = "arn:aws:es:us-east-1:123456789012:domain/d"
	datasetARN  = "arn:aws:cloudwatch:us-east-1:123456789012:dataset/default"
	otherAWSWks = "arn:aws:aps:us-east-1:999999999999:workspace/ws-elsewhere"
)

func scraperInput(workspaceArn string) *driver.CreateScraperInput {
	return &driver.CreateScraperInput{
		Alias:             "prod",
		ConfigurationBlob: b64(validScrape),
		Source: driver.ScraperSource{EKS: &driver.EKSSource{
			ClusterArn: eksCluster, SubnetIDs: []string{"subnet-1"}, SecurityGroupIDs: []string{"sg-1"},
		}},
		Destination: driver.ScraperDestination{AMP: &driver.AMPDestination{WorkspaceArn: workspaceArn}},
		Tags:        map[string]string{"team": "obs"},
	}
}

func vpcSource() driver.ScraperSource {
	return driver.ScraperSource{VPC: &driver.VPCSource{SubnetIDs: []string{"subnet-1"}, SecurityGroupIDs: []string{"sg-1"}}}
}

func TestScraperLifecycle(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	ws := createWorkspace(t, m, "dest")

	in := scraperInput(ws.Arn)
	in.ClientToken = "tok"

	s, err := m.CreateScraper(ctx, in)
	requireNoError(t, err)

	const rolePrefix = "arn:aws:iam::123456789012:role/aws-service-role/scraper.aps.amazonaws.com/AWSServiceRoleForAmazonPrometheusScraper_"
	if !strings.HasPrefix(s.ScraperID, "s-") || !strings.HasSuffix(s.Arn, ":scraper/"+s.ScraperID) ||
		!strings.HasPrefix(s.RoleArn, rolePrefix) || s.Status != driver.StatusActive {
		t.Fatalf("created scraper = %+v", s)
	}

	replay, err := m.CreateScraper(ctx, in)
	requireNoError(t, err)

	if replay.ScraperID != s.ScraperID {
		t.Fatal("a retry created a second scraper")
	}

	// Results and inputs do not alias stored state.
	in.Source.EKS.SubnetIDs[0] = "mutated"
	s.Tags["team"] = "mutated"

	got, err := m.DescribeScraper(ctx, s.ScraperID)
	requireNoError(t, err)

	if got.Source.EKS.SubnetIDs[0] != "subnet-1" || got.Tags["team"] != "obs" || got.ConfigurationBlob != b64(validScrape) {
		t.Fatalf("described scraper = %+v", got)
	}

	// Cross-account roles switch the role; a new destination without them switches back.
	_, err = m.UpdateScraper(ctx, &driver.UpdateScraperInput{
		ScraperID: s.ScraperID, Alias: "renamed", Destination: &driver.ScraperDestination{AMP: &driver.AMPDestination{WorkspaceArn: otherAWSWks}},
		RoleConfiguration: &driver.ScraperRoleConfiguration{TargetRoleArn: "arn:aws:iam::999999999999:role/t"},
	})
	requireNoError(t, err)

	got, err = m.DescribeScraper(ctx, s.ScraperID)
	requireNoError(t, err)

	if got.Alias != "renamed" || got.Destination.AMP.WorkspaceArn != otherAWSWks || got.RoleConfiguration == nil ||
		!strings.Contains(got.RoleArn, "PrometheusScraperInternal_") {
		t.Fatalf("after cross-account update = %+v", got)
	}

	_, err = m.UpdateScraper(ctx, &driver.UpdateScraperInput{
		ScraperID: s.ScraperID, Destination: &driver.ScraperDestination{AMP: &driver.AMPDestination{WorkspaceArn: ws.Arn}},
	})
	requireNoError(t, err)

	got, err = m.DescribeScraper(ctx, s.ScraperID)
	requireNoError(t, err)

	if got.RoleConfiguration != nil || got.RoleArn != s.RoleArn {
		t.Fatalf("role after switching back = %+v, %s", got.RoleConfiguration, got.RoleArn)
	}

	deleted, err := m.DeleteScraper(ctx, s.ScraperID)
	requireNoError(t, err)

	if deleted.Status != driver.StatusDeleting {
		t.Fatalf("delete status = %s", deleted.Status)
	}

	_, err = m.DeleteScraper(ctx, s.ScraperID)
	assertException(t, err, driver.ExResourceNotFound)
	_, err = m.UpdateScraper(ctx, &driver.UpdateScraperInput{ScraperID: s.ScraperID, Alias: "x"})
	assertException(t, err, driver.ExResourceNotFound)
	_, err = m.ListTagsForResource(ctx, s.Arn)
	assertException(t, err, driver.ExResourceNotFound)
}

func TestListScrapersFilters(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	ws := createWorkspace(t, m, "dest")

	a, err := m.CreateScraper(ctx, scraperInput(ws.Arn))
	requireNoError(t, err)

	second := scraperInput("")
	second.Alias = "dev"
	second.Destination = driver.ScraperDestination{CloudWatch: &driver.CloudWatchDestination{DatasetArn: datasetARN}}
	b, err := m.CreateScraper(ctx, second)
	requireNoError(t, err)

	for _, tt := range []struct {
		filters map[string][]string
		want    []string
	}{
		{nil, []string{a.ScraperID, b.ScraperID}},
		{map[string][]string{"alias": {"prod"}}, []string{a.ScraperID}},
		{map[string][]string{"alias": {"prod", "dev"}, "status": {"ACTIVE"}}, []string{a.ScraperID, b.ScraperID}},
		{map[string][]string{"alias": {"prod", "dev"}, "destinationArn": {datasetARN}}, []string{b.ScraperID}},
		{map[string][]string{"sourceArn": {eksCluster}, "alias": {"pro"}}, nil},
	} {
		list, _, err := m.ListScrapers(ctx, tt.filters, driver.Page{})
		requireNoError(t, err)

		ids := map[string]bool{}
		for i := range list {
			ids[list[i].ScraperID] = true
		}

		if len(ids) != len(tt.want) {
			t.Fatalf("filters %v matched %v, want %v", tt.filters, ids, tt.want)
		}

		for _, id := range tt.want {
			if !ids[id] {
				t.Fatalf("filters %v matched %v, want %v", tt.filters, ids, tt.want)
			}
		}
	}

	_, _, err = m.ListScrapers(ctx, map[string][]string{"color": {"red"}}, driver.Page{})
	assertException(t, err, driver.ExValidation)
}

func TestScraperValidation(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	ws := createWorkspace(t, m, "dest")

	for name, change := range map[string]func(*driver.CreateScraperInput){
		"bad alias":          func(in *driver.CreateScraperInput) { in.Alias = "-x" },
		"no source":          func(in *driver.CreateScraperInput) { in.Source = driver.ScraperSource{} },
		"two sources":        func(in *driver.CreateScraperInput) { in.Source.VPC = vpcSource().VPC },
		"bad cluster":        func(in *driver.CreateScraperInput) { in.Source.EKS.ClusterArn = "prod" },
		"no subnets":         func(in *driver.CreateScraperInput) { in.Source.EKS.SubnetIDs = nil },
		"bad subnet":         func(in *driver.CreateScraperInput) { in.Source.EKS.SubnetIDs = []string{"net-1"} },
		"six groups":         func(in *driver.CreateScraperInput) { in.Source.EKS.SecurityGroupIDs = make([]string, 6) },
		"vpc without groups": func(in *driver.CreateScraperInput) { in.Source = vpcSource(); in.Source.VPC.SecurityGroupIDs = nil },
		"no destination":     func(in *driver.CreateScraperInput) { in.Destination = driver.ScraperDestination{} },
		"two destinations": func(in *driver.CreateScraperInput) {
			in.Destination.CloudWatch = &driver.CloudWatchDestination{DatasetArn: datasetARN}
		},
		"bad workspace arn": func(in *driver.CreateScraperInput) { in.Destination.AMP.WorkspaceArn = "ws-1" },
		"bad role": func(in *driver.CreateScraperInput) {
			in.RoleConfiguration = &driver.ScraperRoleConfiguration{SourceRoleArn: "role"}
		},
		"no configuration": func(in *driver.CreateScraperInput) { in.ConfigurationBlob = "" },
		"exporter without its job": func(in *driver.CreateScraperInput) {
			in.Exporters = []driver.ScraperExporter{{OpenSearch: &driver.OpenSearchExporter{DomainArn: searchARN}}}
		},
		"two exporters": func(in *driver.CreateScraperInput) { in.Exporters = make([]driver.ScraperExporter, 2) },
		"empty exporter": func(in *driver.CreateScraperInput) {
			in.Exporters = make([]driver.ScraperExporter, 1)
		},
		"unanchored filter": func(in *driver.CreateScraperInput) {
			in.Exporters = []driver.ScraperExporter{{Kafka: &driver.KafkaExporter{ClusterArn: kafkaARN, TopicFilter: "orders"}}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			in := scraperInput(ws.Arn)
			change(in)

			_, err := m.CreateScraper(ctx, in)
			assertException(t, err, driver.ExValidation)
		})
	}

	_, err := m.CreateScraper(ctx, scraperInput(strings.Replace(ws.Arn, "ws-", "ws-x", 1)))
	assertException(t, err, driver.ExResourceNotFound)
}

func TestScrapeConfigurationValidation(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	ws := createWorkspace(t, m, "dest")

	job := func(lines string) string {
		return "scrape_configs:\n  - job_name: j\n    " + strings.ReplaceAll(lines, "\n", "\n    ") + "\n"
	}

	base := scraperInput(ws.Arn)
	base.Alias = ""

	for _, tt := range []struct {
		name string
		yaml string
		eks  bool
		vpc  bool
	}{
		{"kubernetes", validScrape, true, true},
		{"relabel and paths", job("metrics_path: /m\nrelabel_configs: [{action: keep, regex: x}]"), true, true},
		{"ip target", job("static_configs: [{targets: ['10.0.0.1:9100']}]"), true, true},
		{"api server target", job("static_configs: [{targets: ['kubernetes.default.svc:443']}]"), true, true},
		{"api server without a port", job("static_configs: [{targets: ['kubernetes.default.svc']}]"), true, true},
		{"api server with a word for a port", job("static_configs: [{targets: ['kubernetes.default.svc:invalid']}]"), false, true},
		{"api server with a port out of range", job("static_configs: [{targets: ['kubernetes.default.svc:65536']}]"), false, true},
		{"api server with no port number", job("static_configs: [{targets: ['kubernetes.default.svc:']}]"), false, true},
		{"discovery that is not a list", job("kubernetes_sd_configs: true"), false, false},
		{"discovery with a scalar entry", job("kubernetes_sd_configs: [pod]"), false, false},
		{"discovery from an alias", "scrape_configs:\n  - job_name: a\n    kubernetes_sd_configs: &sd [{role: pod}]\n" +
			"  - job_name: b\n    kubernetes_sd_configs: *sd\n", true, true},
		{"host target", job("static_configs: [{targets: ['db.example.com:9100']}]"), false, true},
		{"dns discovery", job("dns_sd_configs: [{names: [a]}]"), false, true},
		{"ec2 discovery", job("ec2_sd_configs: [{region: us-east-1}]"), false, false},
		{"other credentials file", job("authorization: {type: Bearer, credentials_file: /x}"), false, true},
		{"fast scrape", job("scrape_interval: 10s"), false, false},
		{"fast global scrape", "global: {scrape_interval: 15s}\n", false, false},
		{"timeout over interval", job("scrape_interval: 30s\nscrape_timeout: 1m"), false, false},
		{"timeout over global interval", "global: {scrape_interval: 30s}\n" + job("scrape_timeout: 2m"), false, false},
		{"timeout over default interval", job("scrape_timeout: 2m"), false, false},
		{"global timeout over default interval", "global: {scrape_timeout: 2m}\n", false, false},
		{"timeout within global interval", "global: {scrape_interval: 5m}\n" + job("scrape_timeout: 2m"), true, true},
		{"timeout within own interval", "global: {scrape_interval: 30s}\n" + job("scrape_interval: 5m\nscrape_timeout: 2m"), true, true},
		{"remote write", "remote_write: [{url: x}]\n", false, false},
		{"unnamed job", "scrape_configs: [{metrics_path: /x}]\n", false, false},
		{"repeated job", "scrape_configs: [{job_name: a}, {job_name: a}]\n", false, false},
		{"not yaml", "scrape_configs: [", false, false},
	} {
		for source, ok := range map[string]bool{"eks": tt.eks, "vpc": tt.vpc} {
			t.Run(tt.name+" "+source, func(t *testing.T) {
				in := *base
				in.ConfigurationBlob = b64(tt.yaml)

				if source == "vpc" {
					in.Source = vpcSource()
				}

				s, err := m.CreateScraper(ctx, &in)
				if !ok {
					assertException(t, err, driver.ExValidation)

					return
				}

				requireNoError(t, err)

				_, err = m.DeleteScraper(ctx, s.ScraperID)
				requireNoError(t, err)
			})
		}
	}
}

func TestScraperExporters(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	ws := createWorkspace(t, m, "dest")

	in := scraperInput(ws.Arn)
	in.Source = vpcSource()
	in.ConfigurationBlob = b64("scrape_configs: [{job_name: kafka-exporter}]\n")
	in.Exporters = []driver.ScraperExporter{{Kafka: &driver.KafkaExporter{ClusterArn: kafkaARN, TopicFilter: "^orders.*$"}}}

	s, err := m.CreateScraper(ctx, in)
	requireNoError(t, err)

	// A configuration without the exporter's job is refused and changes nothing.
	_, err = m.UpdateScraper(ctx, &driver.UpdateScraperInput{ScraperID: s.ScraperID, Alias: "new", ConfigurationBlob: b64(validScrape)})
	assertException(t, err, driver.ExValidation)

	got, err := m.DescribeScraper(ctx, s.ScraperID)
	requireNoError(t, err)

	if got.Alias != "prod" || len(got.Exporters) != 1 {
		t.Fatalf("failed update left %+v", got)
	}

	// Dropping the exporter together with its job works.
	_, err = m.UpdateScraper(ctx, &driver.UpdateScraperInput{
		ScraperID: s.ScraperID, ConfigurationBlob: b64(validScrape), Exporters: []driver.ScraperExporter{},
	})
	requireNoError(t, err)

	got, err = m.DescribeScraper(ctx, s.ScraperID)
	requireNoError(t, err)

	if len(got.Exporters) != 0 {
		t.Fatalf("exporters = %+v", got.Exporters)
	}
}

func TestScraperQuota(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	ws := createWorkspace(t, m, "dest")

	for range 10 {
		_, err := m.CreateScraper(ctx, scraperInput(ws.Arn))
		requireNoError(t, err)
	}

	_, err := m.CreateScraper(ctx, scraperInput(ws.Arn))
	assertQuota(t, err, "")
}

// TestDefaultScraperConfiguration proves the default configuration is one a
// scraper can be created with.
func TestDefaultScraperConfiguration(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	ws := createWorkspace(t, m, "dest")

	blob, err := m.GetDefaultScraperConfiguration(ctx)
	requireNoError(t, err)

	raw, err := base64.StdEncoding.DecodeString(blob)
	requireNoError(t, err)

	if !strings.Contains(string(raw), "job_name: pod_exporter") {
		t.Fatalf("default configuration = %s", raw)
	}

	in := scraperInput(ws.Arn)
	in.ConfigurationBlob = blob
	_, err = m.CreateScraper(ctx, in)
	requireNoError(t, err)
}

func TestScraperLoggingConfiguration(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	ws := createWorkspace(t, m, "dest")

	s, err := m.CreateScraper(ctx, scraperInput(ws.Arn))
	requireNoError(t, err)

	id := s.ScraperID

	_, err = m.DescribeScraperLoggingConfiguration(ctx, id)
	assertException(t, err, driver.ExResourceNotFound)
	assertException(t, m.DeleteScraperLoggingConfiguration(ctx, id), driver.ExResourceNotFound)

	update := func(group string, components []driver.ScraperComponent) error {
		_, err := m.UpdateScraperLoggingConfiguration(ctx, &driver.UpdateScraperLoggingConfigurationInput{
			ScraperID: id, LogGroupArn: group, Components: components,
		})

		return err
	}

	assertException(t, update("nope", nil), driver.ExValidation)
	assertException(t, update(logGroup, []driver.ScraperComponent{}), driver.ExValidation)
	assertException(t, update(logGroup, []driver.ScraperComponent{{Type: "X"}}), driver.ExValidation)
	assertException(t, update(logGroup, []driver.ScraperComponent{{Type: "COLLECTOR"}, {Type: "COLLECTOR"}}), driver.ExValidation)

	requireNoError(t, update(logGroup, nil))

	cfg, err := m.DescribeScraperLoggingConfiguration(ctx, id)
	requireNoError(t, err)

	if len(cfg.Components) != 3 {
		t.Fatalf("default components = %+v", cfg.Components)
	}

	requireNoError(t, update(logGroup, []driver.ScraperComponent{{Type: "COLLECTOR", Options: map[string]string{"a": "b"}}}))

	cfg, err = m.DescribeScraperLoggingConfiguration(ctx, id)
	requireNoError(t, err)

	if len(cfg.Components) != 1 || cfg.Components[0].Options["a"] != "b" || cfg.LogGroupArn != logGroup {
		t.Fatalf("logging = %+v", cfg)
	}

	requireNoError(t, m.DeleteScraperLoggingConfiguration(ctx, id))
	_, err = m.DescribeScraperLoggingConfiguration(ctx, id)
	assertException(t, err, driver.ExResourceNotFound)
	_, err = m.DescribeScraperLoggingConfiguration(ctx, "s-missing")
	assertException(t, err, driver.ExResourceNotFound)
}
