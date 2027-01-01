package configservice_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	cfgsdk "github.com/aws/aws-sdk-go-v2/service/configservice"
	cfgtypes "github.com/aws/aws-sdk-go-v2/service/configservice/types"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/eventbridge"
	ebtypes "github.com/aws/aws-sdk-go-v2/service/eventbridge/types"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/sns"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/aws/smithy-go"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// world is a whole emulated account behind real SDK clients.
type world struct {
	url    string
	config *cfgsdk.Client
	ec2    *ec2.Client
	s3     *s3.Client
	sns    *sns.Client
	sqs    *sqs.Client
	bus    *eventbridge.Client
	iam    *iam.Client
}

func newWorld(t *testing.T) *world {
	t.Helper()

	return newWorldIn(t, "us-east-1")
}

func newWorldIn(t *testing.T, region string) *world {
	t.Helper()

	// A time with milliseconds, which a response has to keep.
	clock := config.NewFakeClock(time.Date(2026, 3, 4, 5, 6, 7, 123456789, time.UTC))
	ts := httptest.NewServer(awsserver.NewFromProvider(cloudemu.NewAWS(config.WithClock(clock), config.WithRegion(region))))
	t.Cleanup(ts.Close)

	cfg := sdkconfig.AWS(ts.URL, region, "test", "test", "")

	return &world{
		url: ts.URL, config: cfgsdk.NewFromConfig(cfg), ec2: ec2.NewFromConfig(cfg),
		s3:  s3.NewFromConfig(cfg, func(o *s3.Options) { o.UsePathStyle = true }),
		sns: sns.NewFromConfig(cfg), sqs: sqs.NewFromConfig(cfg), bus: eventbridge.NewFromConfig(cfg),
		iam: iam.NewFromConfig(cfg),
	}
}

func must[T any](out T, err error) func(*testing.T) T {
	return func(t *testing.T) T {
		t.Helper()

		if err != nil {
			t.Fatal(err)
		}

		return out
	}
}

func (w *world) record(t *testing.T, topic *string) {
	t.Helper()

	ctx := context.Background()
	must(w.s3.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String("cfg-logs")}))(t)
	must(w.config.PutConfigurationRecorder(ctx, &cfgsdk.PutConfigurationRecorderInput{
		ConfigurationRecorder: &cfgtypes.ConfigurationRecorder{
			Name: aws.String("default"), RoleARN: aws.String("arn:aws:iam::123456789012:role/config"),
		},
	}))(t)
	must(w.config.PutDeliveryChannel(ctx, &cfgsdk.PutDeliveryChannelInput{DeliveryChannel: &cfgtypes.DeliveryChannel{
		Name: aws.String("default"), S3BucketName: aws.String("cfg-logs"), SnsTopicARN: topic,
	}}))(t)
	must(w.config.StartConfigurationRecorder(ctx, &cfgsdk.StartConfigurationRecorderInput{
		ConfigurationRecorderName: aws.String("default"),
	}))(t)
}

func (w *world) queue(t *testing.T, name string) (url, arn string) {
	t.Helper()

	ctx := context.Background()
	url = *must(w.sqs.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String(name)}))(t).QueueUrl
	attrs := must(w.sqs.GetQueueAttributes(ctx, &sqs.GetQueueAttributesInput{
		QueueUrl: aws.String(url), AttributeNames: []sqstypes.QueueAttributeName{"QueueArn"},
	}))(t)

	return url, attrs.Attributes["QueueArn"]
}

// drain returns the bodies of every message waiting in a queue.
func (w *world) drain(t *testing.T, url string) string {
	t.Helper()

	var all strings.Builder

	for {
		out := must(w.sqs.ReceiveMessage(context.Background(), &sqs.ReceiveMessageInput{
			QueueUrl: aws.String(url), MaxNumberOfMessages: 10, VisibilityTimeout: 600,
		}))(t)
		if len(out.Messages) == 0 {
			return all.String()
		}

		for i := range out.Messages {
			all.WriteString(*out.Messages[i].Body + "\n")
		}
	}
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()

	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) || apiErr.ErrorCode() != code {
		t.Errorf("error %v, want %s", err, code)
	}
}

func managedRule(name, id string) *cfgsdk.PutConfigRuleInput {
	return &cfgsdk.PutConfigRuleInput{ConfigRule: &cfgtypes.ConfigRule{
		ConfigRuleName: aws.String(name),
		Source:         &cfgtypes.Source{Owner: cfgtypes.OwnerAws, SourceIdentifier: aws.String(id)},
	}}
}

func (w *world) compliance(t *testing.T, rule string) cfgtypes.ComplianceType {
	t.Helper()

	out := must(w.config.DescribeComplianceByConfigRule(context.Background(), &cfgsdk.DescribeComplianceByConfigRuleInput{
		ConfigRuleNames: []string{rule},
	}))(t)

	return out.ComplianceByConfigRules[0].Compliance.ComplianceType
}

func TestSDKRecorderEvaluatesRealResources(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)

	// Both change events reach a queue through an EventBridge rule.
	url, arn := w.queue(t, "events")
	must(w.bus.PutRule(ctx, &eventbridge.PutRuleInput{
		Name: aws.String("cfg"), EventPattern: aws.String(`{"source":["aws.config"]}`),
	}))(t)
	must(w.bus.PutTargets(ctx, &eventbridge.PutTargetsInput{
		Rule: aws.String("cfg"), Targets: []ebtypes.Target{{Id: aws.String("q"), Arn: aws.String(arn)}},
	}))(t)

	vpc := must(w.ec2.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String("10.0.0.0/16")}))(t).Vpc.VpcId
	sg := *must(w.ec2.CreateSecurityGroup(ctx, &ec2.CreateSecurityGroupInput{
		GroupName: aws.String("web"), Description: aws.String("web"), VpcId: vpc,
	}))(t).GroupId
	ssh := []ec2types.IpPermission{{
		IpProtocol: aws.String("tcp"), FromPort: aws.Int32(22), ToPort: aws.Int32(22),
		IpRanges: []ec2types.IpRange{{CidrIp: aws.String("0.0.0.0/0")}},
	}}
	must(w.ec2.AuthorizeSecurityGroupIngress(ctx, &ec2.AuthorizeSecurityGroupIngressInput{
		GroupId: aws.String(sg), IpPermissions: ssh,
	}))(t)

	w.record(t, nil)
	must(w.config.PutConfigRule(ctx, managedRule("ssh", "INCOMING_SSH_DISABLED")))(t)
	must(w.config.PutConfigRule(ctx, managedRule("versioned", "S3_BUCKET_VERSIONING_ENABLED")))(t)

	found := must(w.config.ListDiscoveredResources(ctx, &cfgsdk.ListDiscoveredResourcesInput{
		ResourceType: cfgtypes.ResourceTypeSecurityGroup,
	}))(t)

	listed := false
	for _, r := range found.ResourceIdentifiers {
		listed = listed || (*r.ResourceId == sg && aws.ToString(r.ResourceName) == "web")
	}

	if !listed || found.NextToken != nil {
		t.Fatalf("the group was not discovered: %+v", found)
	}

	if got := w.compliance(t, "ssh"); got != cfgtypes.ComplianceTypeNonCompliant {
		t.Fatalf("ssh: %s", got)
	}

	details := must(w.config.GetComplianceDetailsByResource(ctx, &cfgsdk.GetComplianceDetailsByResourceInput{
		ResourceType: aws.String("AWS::EC2::SecurityGroup"), ResourceId: aws.String(sg),
	}))(t)
	if len(details.EvaluationResults) != 1 ||
		*details.EvaluationResults[0].EvaluationResultIdentifier.EvaluationResultQualifier.ConfigRuleName != "ssh" {
		t.Fatalf("details: %+v", details.EvaluationResults)
	}

	byResource := must(w.config.DescribeComplianceByResource(ctx, &cfgsdk.DescribeComplianceByResourceInput{
		ComplianceTypes: []cfgtypes.ComplianceType{cfgtypes.ComplianceTypeNonCompliant},
	}))(t)
	if len(byResource.ComplianceByResources) != 2 {
		t.Fatalf("non-compliant resources: %+v", byResource.ComplianceByResources)
	}

	must(w.ec2.RevokeSecurityGroupIngress(ctx, &ec2.RevokeSecurityGroupIngressInput{
		GroupId: aws.String(sg), IpPermissions: ssh,
	}))(t)
	must(w.s3.PutBucketVersioning(ctx, &s3.PutBucketVersioningInput{
		Bucket:                  aws.String("cfg-logs"),
		VersioningConfiguration: &s3types.VersioningConfiguration{Status: s3types.BucketVersioningStatusEnabled},
	}))(t)
	must(w.config.StartConfigRulesEvaluation(ctx, &cfgsdk.StartConfigRulesEvaluationInput{
		ConfigRuleNames: []string{"ssh", "versioned"},
	}))(t)

	for _, rule := range []string{"ssh", "versioned"} {
		if got := w.compliance(t, rule); got != cfgtypes.ComplianceTypeCompliant {
			t.Errorf("%s after the fix: %s", rule, got)
		}
	}

	history := must(w.config.GetResourceConfigHistory(ctx, &cfgsdk.GetResourceConfigHistoryInput{
		ResourceType: cfgtypes.ResourceTypeSecurityGroup, ResourceId: aws.String(sg),
		ChronologicalOrder: cfgtypes.ChronologicalOrderForward,
	}))(t)
	if n := len(history.ConfigurationItems); n != 2 ||
		history.ConfigurationItems[0].ConfigurationItemStatus != cfgtypes.ConfigurationItemStatusResourceDiscovered {
		t.Fatalf("history has %d items: %+v", n, history.ConfigurationItems)
	}

	events := w.drain(t, url)
	for _, want := range []string{
		"Config Configuration Item Change", "Config Rules Compliance Change", sg, `"changeType":"UPDATE"`,
	} {
		if !strings.Contains(events, want) {
			t.Errorf("no %q among the events", want)
		}
	}
}

func TestSDKConformancePackFromS3(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	w.record(t, nil)

	template := `
Resources:
  Versioned:
    Type: AWS::Config::ConfigRule
    Properties:
      ConfigRuleName: versioned
      Source:
        Owner: AWS
        SourceIdentifier: S3_BUCKET_VERSIONING_ENABLED
`
	must(w.s3.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String("cfg-logs"), Key: aws.String("pack.yaml"), Body: strings.NewReader(template),
	}))(t)

	in := &cfgsdk.PutConformancePackInput{
		ConformancePackName: aws.String("pack"), TemplateS3Uri: aws.String("s3://cfg-logs/pack.yaml"),
	}
	must(w.config.PutConformancePack(ctx, in))(t)

	rules := must(w.config.DescribeConfigRules(ctx, &cfgsdk.DescribeConfigRulesInput{}))(t).ConfigRules
	if len(rules) != 1 || !strings.HasPrefix(*rules[0].ConfigRuleName, "versioned-conformance-pack-") {
		t.Fatalf("deployed rules: %+v", rules)
	}

	sum := must(w.config.GetConformancePackComplianceSummary(ctx, &cfgsdk.GetConformancePackComplianceSummaryInput{
		ConformancePackNames: []string{"pack"},
	}))(t).ConformancePackComplianceSummaryList
	if sum[0].ConformancePackComplianceStatus != cfgtypes.ConformancePackComplianceTypeNonCompliant {
		t.Errorf("summary: %+v", sum)
	}

	list := must(w.config.DescribeConformancePackCompliance(ctx, &cfgsdk.DescribeConformancePackComplianceInput{
		ConformancePackName: aws.String("pack"),
	}))(t).ConformancePackRuleComplianceList
	if len(list) != 1 || list[0].ComplianceType != cfgtypes.ConformancePackComplianceTypeNonCompliant {
		t.Errorf("rule compliance: %+v", list)
	}

	det := must(w.config.GetConformancePackComplianceDetails(ctx, &cfgsdk.GetConformancePackComplianceDetailsInput{
		ConformancePackName: aws.String("pack"),
	}))(t).ConformancePackRuleEvaluationResults
	if len(det) != 1 || *det[0].EvaluationResultIdentifier.EvaluationResultQualifier.ResourceId != "cfg-logs" {
		t.Errorf("details: %+v", det)
	}

	scores := must(w.config.ListConformancePackComplianceScores(ctx, &cfgsdk.ListConformancePackComplianceScoresInput{}))(t)
	if *scores.ConformancePackComplianceScores[0].Score != "0.00" {
		t.Errorf("score: %s", *scores.ConformancePackComplianceScores[0].Score)
	}

	_, err := w.config.DeleteConfigRule(ctx, &cfgsdk.DeleteConfigRuleInput{ConfigRuleName: rules[0].ConfigRuleName})
	wantCode(t, err, "ResourceInUseException")

	in.TemplateS3Uri = aws.String("s3://cfg-logs/missing.yaml")
	_, err = w.config.PutConformancePack(ctx, in)
	wantCode(t, err, "ConformancePackTemplateValidationException")

	must(w.config.DeleteConformancePack(ctx, &cfgsdk.DeleteConformancePackInput{ConformancePackName: aws.String("pack")}))(t)

	if left := must(w.config.DescribeConfigRules(ctx, &cfgsdk.DescribeConfigRulesInput{}))(t).ConfigRules; len(left) != 0 {
		t.Errorf("rules left behind: %+v", left)
	}
}

func TestSDKSnapshotDelivery(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)

	topic := must(w.sns.CreateTopic(ctx, &sns.CreateTopicInput{Name: aws.String("cfg")}))(t).TopicArn
	url, arn := w.queue(t, "mail")
	must(w.sns.Subscribe(ctx, &sns.SubscribeInput{
		TopicArn: topic, Protocol: aws.String("sqs"), Endpoint: aws.String(arn),
	}))(t)
	w.record(t, topic)

	id := *must(w.config.DeliverConfigSnapshot(ctx, &cfgsdk.DeliverConfigSnapshotInput{
		DeliveryChannelName: aws.String("default"),
	}))(t).ConfigSnapshotId

	objs := must(w.s3.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
		Bucket: aws.String("cfg-logs"), Prefix: aws.String("AWSLogs/"),
	}))(t).Contents
	if len(objs) != 1 || !strings.HasSuffix(*objs[0].Key, id+".json.gz") {
		t.Fatalf("delivered objects: %+v", objs)
	}

	body := must(w.s3.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String("cfg-logs"), Key: objs[0].Key}))(t).Body
	raw := must(io.ReadAll(body))(t)

	var file struct {
		ConfigurationItems []struct{ ResourceType string }
	}
	if err := json.NewDecoder(must(gzip.NewReader(bytes.NewReader(raw)))(t)).Decode(&file); err != nil {
		t.Fatal(err)
	}

	if len(file.ConfigurationItems) == 0 {
		t.Error("the snapshot has no items")
	}

	if mail := w.drain(t, url); !strings.Contains(mail, "ConfigurationSnapshotDeliveryCompleted") ||
		!strings.Contains(mail, "ConfigurationItemChangeNotification") {
		t.Errorf("notifications: %.500s", mail)
	}

	status := must(w.config.DescribeDeliveryChannelStatus(ctx, &cfgsdk.DescribeDeliveryChannelStatusInput{}))(t)
	if st := status.DeliveryChannelsStatus[0]; st.ConfigSnapshotDeliveryInfo.LastStatus != cfgtypes.DeliveryStatusSuccess ||
		st.ConfigStreamDeliveryInfo.LastStatus != cfgtypes.DeliveryStatusSuccess {
		t.Errorf("channel status: %+v", st)
	}

	_, err := w.config.DeliverConfigSnapshot(ctx, &cfgsdk.DeliverConfigSnapshotInput{DeliveryChannelName: aws.String("x")})
	wantCode(t, err, "NoSuchDeliveryChannelException")

	_, err = w.config.PutDeliveryChannel(ctx, &cfgsdk.PutDeliveryChannelInput{
		DeliveryChannel: &cfgtypes.DeliveryChannel{Name: aws.String("default")},
	})
	wantCode(t, err, "InvalidParameterValueException")
}

func TestSDKRecorderDefaultsAndQueries(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	w.record(t, nil)

	rec := must(w.config.DescribeConfigurationRecorders(ctx, &cfgsdk.DescribeConfigurationRecordersInput{}))(t).ConfigurationRecorders[0]
	if g := rec.RecordingGroup; g == nil || !g.AllSupported || g.IncludeGlobalResourceTypes || g.ResourceTypes == nil ||
		g.RecordingStrategy.UseOnly != cfgtypes.RecordingStrategyTypeAllSupportedResourceTypes {
		t.Errorf("recording group: %+v", g)
	}

	if m := rec.RecordingMode; m == nil || m.RecordingFrequency != cfgtypes.RecordingFrequencyContinuous {
		t.Errorf("recording mode: %+v", m)
	}

	sel := must(w.config.SelectResourceConfig(ctx, &cfgsdk.SelectResourceConfigInput{
		Expression: aws.String("SELECT resourceid, resourceType WHERE resourceType = 'AWS::S3::Bucket'"),
	}))(t)
	if len(sel.Results) != 1 || sel.Results[0] != `{"resourceId":"cfg-logs","resourceType":"AWS::S3::Bucket"}` {
		t.Errorf("results: %v", sel.Results)
	}

	if q := sel.QueryInfo; q == nil || len(q.SelectFields) != 2 || *q.SelectFields[0].Name != "resourceId" {
		t.Errorf("query info: %+v", q)
	}

	// The last page has no token at all, not an empty one.
	must(w.config.PutAggregationAuthorization(ctx, &cfgsdk.PutAggregationAuthorizationInput{
		AuthorizedAccountId: aws.String("123456789012"), AuthorizedAwsRegion: aws.String("us-east-1"),
	}))(t)
	must(w.config.PutConfigurationAggregator(ctx, &cfgsdk.PutConfigurationAggregatorInput{
		ConfigurationAggregatorName: aws.String("agg"),
		AccountAggregationSources: []cfgtypes.AccountAggregationSource{{
			AccountIds: []string{"123456789012"}, AllAwsRegions: true,
		}},
	}))(t)

	for op, body := range map[string]string{
		"GetDiscoveredResourceCounts":          `{}`,
		"GetAggregateDiscoveredResourceCounts": `{"ConfigurationAggregatorName":"agg"}`,
	} {
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, w.url, strings.NewReader(body))
		req.Header.Set("X-Amz-Target", "StarlingDoveService."+op)
		req.Header.Set("Content-Type", "application/x-amz-json-1.1")

		resp := must(http.DefaultClient.Do(req))(t)
		raw := string(must(io.ReadAll(resp.Body))(t))
		_ = resp.Body.Close()

		if resp.StatusCode != http.StatusOK || strings.Contains(strings.ToLower(raw), "nexttoken") {
			t.Errorf("%s: %d %s", op, resp.StatusCode, raw)
		}
	}

	counts := must(w.config.GetAggregateDiscoveredResourceCounts(ctx, &cfgsdk.GetAggregateDiscoveredResourceCountsInput{
		ConfigurationAggregatorName: aws.String("agg"), GroupByKey: cfgtypes.ResourceCountGroupKeyResourceType,
	}))(t)
	if counts.TotalDiscoveredResources == 0 || len(counts.GroupedResourceCounts) == 0 || counts.GroupedResourceCounts[0].ResourceCount == 0 {
		t.Errorf("aggregate counts: %+v", counts)
	}

	ids := must(w.config.ListAggregateDiscoveredResources(ctx, &cfgsdk.ListAggregateDiscoveredResourcesInput{
		ConfigurationAggregatorName: aws.String("agg"), ResourceType: cfgtypes.ResourceTypeBucket,
	}))(t).ResourceIdentifiers
	if len(ids) != 1 || aws.ToString(ids[0].ResourceId) != "cfg-logs" {
		t.Errorf("aggregate resources: %+v", ids)
	}
}

// TestSDKAnswersComeFromTheProvider checks the answers the handler used to make
// up itself.
func TestSDKAnswersComeFromTheProvider(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()

	topic := must(w.sns.CreateTopic(ctx, &sns.CreateTopicInput{Name: aws.String("cfg")}))(t).TopicArn
	w.record(t, topic)
	must(w.s3.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String("more")}))(t)
	must(w.config.PutConfigRule(ctx, managedRule("logging", "S3_BUCKET_LOGGING_ENABLED")))(t)

	sums := must(w.config.GetComplianceSummaryByResourceType(ctx, &cfgsdk.GetComplianceSummaryByResourceTypeInput{
		ResourceTypes: []string{"AWS::EC2::Volume", "AWS::S3::Bucket"},
	}))(t).ComplianceSummariesByResourceType
	if len(sums) != 2 || aws.ToString(sums[0].ResourceType) != "AWS::EC2::Volume" ||
		sums[0].ComplianceSummary.NonCompliantResourceCount.CappedCount != 0 ||
		sums[1].ComplianceSummary.NonCompliantResourceCount.CappedCount != 2 {
		t.Errorf("summaries: %+v", sums)
	}

	total := must(w.config.GetComplianceSummaryByResourceType(ctx, &cfgsdk.GetComplianceSummaryByResourceTypeInput{}))(t)
	if all := total.ComplianceSummariesByResourceType; len(all) != 1 || all[0].ResourceType != nil ||
		all[0].ComplianceSummary.NonCompliantResourceCount.CappedCount != 2 {
		t.Errorf("total summary: %+v", all)
	}

	counts := func(key cfgtypes.ResourceCountGroupKey) (*cfgsdk.GetAggregateDiscoveredResourceCountsOutput, error) {
		return w.config.GetAggregateDiscoveredResourceCounts(ctx, &cfgsdk.GetAggregateDiscoveredResourceCountsInput{
			ConfigurationAggregatorName: aws.String("agg"), GroupByKey: key,
		})
	}

	must(w.config.PutConfigurationAggregator(ctx, &cfgsdk.PutConfigurationAggregatorInput{
		ConfigurationAggregatorName: aws.String("agg"),
		AccountAggregationSources: []cfgtypes.AccountAggregationSource{{
			AccountIds: []string{"123456789012"}, AllAwsRegions: true,
		}},
	}))(t)
	must(w.config.PutAggregationAuthorization(ctx, &cfgsdk.PutAggregationAuthorizationInput{
		AuthorizedAccountId: aws.String("123456789012"), AuthorizedAwsRegion: aws.String("us-east-1"),
	}))(t)

	byRegion := must(counts(cfgtypes.ResourceCountGroupKeyAwsRegion))(t)
	if g := byRegion.GroupedResourceCounts; len(g) != 1 || aws.ToString(g[0].GroupName) != "us-east-1" ||
		g[0].ResourceCount != byRegion.TotalDiscoveredResources || g[0].ResourceCount == 0 {
		t.Errorf("counts by region: %+v", g)
	}

	_, err := counts("BOGUS")
	wantCode(t, err, "ValidationException")

	_, err = w.config.GetResourceConfigHistory(ctx, &cfgsdk.GetResourceConfigHistoryInput{
		ResourceType: cfgtypes.ResourceTypeBucket, ResourceId: aws.String("more"), ChronologicalOrder: "BOGUS",
	})
	wantCode(t, err, "ValidationException")

	channel := must(w.config.DescribeDeliveryChannels(ctx, &cfgsdk.DescribeDeliveryChannelsInput{}))(t).DeliveryChannels[0]
	channel.SnsTopicARN = nil
	must(w.config.PutDeliveryChannel(ctx, &cfgsdk.PutDeliveryChannelInput{DeliveryChannel: &channel}))(t)

	st := must(w.config.DescribeDeliveryChannelStatus(ctx, &cfgsdk.DescribeDeliveryChannelStatusInput{}))(t).DeliveryChannelsStatus[0]
	if info := st.ConfigStreamDeliveryInfo; info == nil || info.LastStatus != cfgtypes.DeliveryStatusNotApplicable ||
		info.LastStatusChangeTime != nil {
		t.Errorf("stream status without a topic: %+v", info)
	}
}

func TestSDKHistoryUpToTheCaptureTime(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	w.record(t, nil)

	in := &cfgsdk.GetResourceConfigHistoryInput{ResourceType: cfgtypes.ResourceTypeBucket, ResourceId: aws.String("cfg-logs")}
	items := must(w.config.GetResourceConfigHistory(ctx, in))(t).ConfigurationItems

	if len(items) != 1 || items[0].ConfigurationItemCaptureTime.Nanosecond() != 123000000 {
		t.Fatalf("history: %+v", items)
	}

	in.EarlierTime, in.LaterTime = items[0].ConfigurationItemCaptureTime, items[0].ConfigurationItemCaptureTime
	if got := must(w.config.GetResourceConfigHistory(ctx, in))(t).ConfigurationItems; len(got) != 1 {
		t.Fatalf("the item is not in a window that ends at its capture time")
	}
}

func TestSDKAggregateIdentifiersOfOtherSources(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	w.record(t, nil)

	const account = "123456789012"

	must(w.config.PutConfigurationAggregator(ctx, &cfgsdk.PutConfigurationAggregatorInput{
		ConfigurationAggregatorName: aws.String("agg"),
		AccountAggregationSources:   []cfgtypes.AccountAggregationSource{{AccountIds: []string{account}, AllAwsRegions: true}},
	}))(t)
	must(w.config.PutAggregationAuthorization(ctx, &cfgsdk.PutAggregationAuthorizationInput{
		AuthorizedAccountId: aws.String(account), AuthorizedAwsRegion: aws.String("us-east-1"),
	}))(t)

	id := func(account, region, name string) cfgtypes.AggregateResourceIdentifier {
		return cfgtypes.AggregateResourceIdentifier{
			ResourceType: cfgtypes.ResourceTypeBucket, ResourceId: aws.String(name), ResourceName: aws.String(name),
			SourceAccountId: aws.String(account), SourceRegion: aws.String(region),
		}
	}
	local, foreign := id(account, "us-east-1", "cfg-logs"), id("999999999999", "eu-west-1", "cfg-logs")

	got := must(w.config.BatchGetAggregateResourceConfig(ctx, &cfgsdk.BatchGetAggregateResourceConfigInput{
		ConfigurationAggregatorName: aws.String("agg"),
		ResourceIdentifiers:         []cfgtypes.AggregateResourceIdentifier{local, foreign, id(account, "us-east-1", "nope")},
	}))(t)
	if len(got.BaseConfigurationItems) != 1 || len(got.UnprocessedResourceIdentifiers) != 2 {
		t.Fatalf("batch: %+v", got)
	}

	u := got.UnprocessedResourceIdentifiers[0]
	if *u.SourceAccountId != "999999999999" || *u.SourceRegion != "eu-west-1" || *u.ResourceName != "cfg-logs" {
		t.Errorf("the other source came back as %s %s", *u.SourceAccountId, *u.SourceRegion)
	}

	if u = got.UnprocessedResourceIdentifiers[1]; *u.ResourceName != "nope" || *u.SourceAccountId != account {
		t.Errorf("the unknown resource came back as %s in %s", *u.ResourceName, *u.SourceAccountId)
	}

	in := &cfgsdk.GetAggregateResourceConfigInput{ConfigurationAggregatorName: aws.String("agg"), ResourceIdentifier: &foreign}
	_, err := w.config.GetAggregateResourceConfig(ctx, in)
	wantCode(t, err, "ResourceNotDiscoveredException")

	in.ResourceIdentifier = &local
	must(w.config.GetAggregateResourceConfig(ctx, in))(t)
}

func TestSDKDetailsRefuseInsufficientData(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	w.record(t, nil)
	must(w.config.PutConfigRule(ctx, managedRule("r", "S3_BUCKET_VERSIONING_ENABLED")))(t)

	byRule := &cfgsdk.GetComplianceDetailsByConfigRuleInput{ConfigRuleName: aws.String("r")}
	byResource := &cfgsdk.GetComplianceDetailsByResourceInput{ResourceType: aws.String("AWS::S3::Bucket"), ResourceId: aws.String("cfg-logs")}

	if n := len(must(w.config.GetComplianceDetailsByConfigRule(ctx, byRule))(t).EvaluationResults); n != 1 {
		t.Errorf("%d results by rule, want 1", n)
	}

	if n := len(must(w.config.GetComplianceDetailsByResource(ctx, byResource))(t).EvaluationResults); n != 1 {
		t.Errorf("%d results by resource, want 1", n)
	}

	byRule.ComplianceTypes = []cfgtypes.ComplianceType{cfgtypes.ComplianceTypeInsufficientData}
	byResource.ComplianceTypes = byRule.ComplianceTypes

	_, err := w.config.GetComplianceDetailsByConfigRule(ctx, byRule)
	wantCode(t, err, "InvalidParameterValueException")

	_, err = w.config.GetComplianceDetailsByResource(ctx, byResource)
	wantCode(t, err, "InvalidParameterValueException")
}

func TestSDKRecordsIAMOnlyInOlderRegions(t *testing.T) {
	ctx := context.Background()

	for region, want := range map[string]int{"us-east-1": 1, "ap-south-2": 0} {
		w := newWorldIn(t, region)
		must(w.iam.CreateUser(ctx, &iam.CreateUserInput{UserName: aws.String("u")}))(t)
		must(w.config.PutConfigurationRecorder(ctx, &cfgsdk.PutConfigurationRecorderInput{
			ConfigurationRecorder: &cfgtypes.ConfigurationRecorder{
				Name: aws.String("default"), RoleARN: aws.String("arn:aws:iam::123456789012:role/config"),
				RecordingGroup: &cfgtypes.RecordingGroup{AllSupported: true, IncludeGlobalResourceTypes: true},
			},
		}))(t)
		must(w.s3.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String("cfg-logs"), CreateBucketConfiguration: location(region)}))(t)
		must(w.config.PutDeliveryChannel(ctx, &cfgsdk.PutDeliveryChannelInput{DeliveryChannel: &cfgtypes.DeliveryChannel{
			Name: aws.String("default"), S3BucketName: aws.String("cfg-logs"),
		}}))(t)
		must(w.config.StartConfigurationRecorder(ctx, &cfgsdk.StartConfigurationRecorderInput{
			ConfigurationRecorderName: aws.String("default"),
		}))(t)

		found := must(w.config.ListDiscoveredResources(ctx, &cfgsdk.ListDiscoveredResourcesInput{
			ResourceType: cfgtypes.ResourceTypeUser,
		}))(t).ResourceIdentifiers
		if len(found) != want {
			t.Errorf("%s: %d IAM users recorded, want %d", region, len(found), want)
		}
	}
}

// location is the bucket configuration for a region: none in us-east-1.
func location(region string) *s3types.CreateBucketConfiguration {
	if region == "us-east-1" {
		return nil
	}

	return &s3types.CreateBucketConfiguration{LocationConstraint: s3types.BucketLocationConstraint(region)}
}

func TestSDKRulesWaitForTheFirstStart(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	must(w.config.PutConfigurationRecorder(ctx, &cfgsdk.PutConfigurationRecorderInput{
		ConfigurationRecorder: &cfgtypes.ConfigurationRecorder{
			Name: aws.String("default"), RoleARN: aws.String("arn:aws:iam::123456789012:role/config"),
		},
	}))(t)
	must(w.config.PutConfigRule(ctx, managedRule("r", "S3_BUCKET_VERSIONING_ENABLED")))(t)

	started := func() bool {
		out := must(w.config.DescribeConfigRuleEvaluationStatus(ctx, &cfgsdk.DescribeConfigRuleEvaluationStatusInput{}))(t)
		return len(out.ConfigRulesEvaluationStatus) == 1 && out.ConfigRulesEvaluationStatus[0].FirstEvaluationStarted
	}

	if started() {
		t.Error("the rule was evaluated before the recorder started")
	}

	w.record(t, nil)

	if !started() {
		t.Error("the rule was not evaluated when the recorder started")
	}
}

func TestSDKPackDetailsLeaveOutNotApplicable(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	w.record(t, nil)
	must(w.config.PutConformancePack(ctx, &cfgsdk.PutConformancePackInput{
		ConformancePackName: aws.String("pack"),
		TemplateBody: aws.String(`
Resources:
  Check:
    Type: AWS::Config::ConfigRule
    Properties:
      ConfigRuleName: check
      Source:
        Owner: AWS
        SourceIdentifier: AWS_CONFIG_PROCESS_CHECK
`),
	}))(t)

	rule := must(w.config.DescribeConfigRules(ctx, &cfgsdk.DescribeConfigRulesInput{}))(t).ConfigRules[0].ConfigRuleName
	for id, compliance := range map[string]cfgtypes.ComplianceType{
		"a": cfgtypes.ComplianceTypeNotApplicable, "b": cfgtypes.ComplianceTypeCompliant,
	} {
		must(w.config.PutExternalEvaluation(ctx, &cfgsdk.PutExternalEvaluationInput{
			ConfigRuleName: rule,
			ExternalEvaluation: &cfgtypes.ExternalEvaluation{
				ComplianceResourceType: aws.String("AWS::S3::Bucket"), ComplianceResourceId: aws.String(id),
				ComplianceType: compliance, OrderingTimestamp: aws.Time(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)),
			},
		}))(t)
	}

	det := must(w.config.GetConformancePackComplianceDetails(ctx, &cfgsdk.GetConformancePackComplianceDetailsInput{
		ConformancePackName: aws.String("pack"),
	}))(t).ConformancePackRuleEvaluationResults
	if len(det) != 1 || *det[0].EvaluationResultIdentifier.EvaluationResultQualifier.ResourceId != "b" {
		t.Errorf("details: %+v", det)
	}
}

func TestSDKExternalEvaluationNeedsAProcessCheck(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	w.record(t, nil)
	must(w.config.PutConfigRule(ctx, &cfgsdk.PutConfigRuleInput{ConfigRule: &cfgtypes.ConfigRule{
		ConfigRuleName: aws.String("versioned"),
		Source:         &cfgtypes.Source{Owner: cfgtypes.OwnerAws, SourceIdentifier: aws.String("S3_BUCKET_VERSIONING_ENABLED")},
	}}))(t)

	_, err := w.config.PutExternalEvaluation(ctx, &cfgsdk.PutExternalEvaluationInput{
		ConfigRuleName: aws.String("versioned"),
		ExternalEvaluation: &cfgtypes.ExternalEvaluation{
			ComplianceResourceType: aws.String("AWS::S3::Bucket"), ComplianceResourceId: aws.String("cfg-logs"),
			ComplianceType: cfgtypes.ComplianceTypeCompliant, OrderingTimestamp: aws.Time(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)),
		},
	})
	wantCode(t, err, "NoSuchConfigRuleException")
}
