package configservice

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/configservice/driver"
	notifdriver "github.com/stackshy/cloudemu/v2/services/notification/driver"
)

// account is a fake account: the inventory, bus, topic and bucket behind Config.
type account struct {
	mu     sync.Mutex
	items  map[string]driver.ConfigurationItem
	events []busEvent
	mails  []notifdriver.PublishInput
	files  map[string][]byte
	putErr error
}

type busEvent struct {
	detailType string
	detail     map[string]any
}

func (a *account) list(context.Context) ([]driver.ConfigurationItem, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	out := make([]driver.ConfigurationItem, 0, len(a.items))
	for _, i := range a.items {
		out = append(out, copyItem(&i))
	}

	return out, nil
}

func (a *account) set(i driver.ConfigurationItem) {
	a.mu.Lock()
	defer a.mu.Unlock()

	a.items[i.ResourceType+"|"+i.ResourceID] = i
}

func (a *account) remove(typ, id string) {
	a.mu.Lock()
	defer a.mu.Unlock()

	delete(a.items, typ+"|"+id)
}

func (a *account) PublishServiceEvent(_ context.Context, _, detailType string, detail any, _ []string) {
	doc, _ := json.Marshal(detail)
	ev := busEvent{detailType: detailType}
	_ = json.Unmarshal(doc, &ev.detail)

	a.mu.Lock()
	defer a.mu.Unlock()

	a.events = append(a.events, ev)
}

func (a *account) Publish(_ context.Context, in notifdriver.PublishInput) (*notifdriver.PublishOutput, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if in.TopicID == "gone" {
		return nil, cerrors.New(cerrors.NotFound, "topic not found")
	}

	a.mails = append(a.mails, in)

	return &notifdriver.PublishOutput{}, nil
}

func (a *account) PutObject(_ context.Context, bucket, key string, data []byte, _ string, _ map[string]string) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.putErr != nil {
		return a.putErr
	}

	a.files[bucket+"/"+key] = data

	return nil
}

func (a *account) BucketExists(name string) bool { return name != "missing" }

func (a *account) take(detailType string) []map[string]any {
	a.mu.Lock()
	defer a.mu.Unlock()

	var out []map[string]any

	var rest []busEvent

	for _, e := range a.events {
		if e.detailType == detailType {
			out = append(out, e.detail)
		} else {
			rest = append(rest, e)
		}
	}

	a.events = rest

	return out
}

func securityGroup(id string, tags map[string]string, sshFrom ...string) driver.ConfigurationItem {
	perms := []map[string]any{}
	for _, cidr := range sshFrom {
		perms = append(perms, map[string]any{
			"ipProtocol": "tcp", "fromPort": 22, "toPort": 22, "ipv4Ranges": []any{map[string]any{"cidrIp": cidr}},
		})
	}

	doc, _ := json.Marshal(map[string]any{"groupId": id, "groupName": "web", "ipPermissions": perms})

	return driver.ConfigurationItem{ResourceType: typeSecurityGroup, ResourceID: id, Configuration: string(doc), Tags: tags}
}

func newAccount(t *testing.T) (*Mock, *account, *config.FakeClock) {
	t.Helper()

	clock := config.NewFakeClock(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC))
	m := New(config.NewOptions(config.WithClock(clock)))
	a := &account{items: map[string]driver.ConfigurationItem{}, files: map[string][]byte{}}
	m.SetInventory(a.list)
	m.SetEventPublisher(a)
	m.SetTopicPublisher(a)
	m.SetSnapshotStore(a)

	return m, a, clock
}

func startRecorder(t *testing.T, m *Mock, topic string) {
	t.Helper()
	putRecorder(t, m, "default")

	if err := m.PutDeliveryChannel(context.Background(), driver.DeliveryChannel{
		Name: "default", S3BucketName: "bkt", S3KeyPrefix: "cfg", SnsTopicARN: topic,
	}); err != nil {
		t.Fatal(err)
	}

	if err := m.StartConfigurationRecorder(context.Background(), "default"); err != nil {
		t.Fatal(err)
	}
}

func managed(name, id, params string) driver.ConfigRule {
	return driver.ConfigRule{
		ConfigRuleName: name, InputParameters: params, Source: &driver.RuleSource{Owner: "AWS", SourceIdentifier: id},
	}
}

func ruleCompliance(t *testing.T, m *Mock, name string) string {
	t.Helper()

	rules, _, err := m.DescribeComplianceByConfigRule(context.Background(), []string{name}, driver.Page{})
	if err != nil || len(rules) != 1 {
		t.Fatalf("compliance of %s: %v %v", name, rules, err)
	}

	return rules[0].Compliance
}

func TestRecorderDiscoversUpdatesAndDeletes(t *testing.T) {
	m, a, clock := newAccount(t)
	ctx := context.Background()

	a.set(securityGroup("sg-1", nil))

	// Nothing is recorded before the recorder starts.
	putRecorder(t, m, "default")

	if keys, _, _ := m.ListDiscoveredResources(ctx, "", nil, driver.Page{}); len(keys) != 0 {
		t.Fatalf("recorded without a running recorder: %v", keys)
	}

	startRecorder(t, m, "")

	if keys, _, _ := m.ListDiscoveredResources(ctx, typeSecurityGroup, nil, driver.Page{}); len(keys) != 1 {
		t.Fatalf("not discovered: %v", keys)
	}

	clock.Advance(time.Minute)
	a.set(securityGroup("sg-1", map[string]string{"env": "dev"}))
	clock.Advance(time.Minute)

	if !m.Tick(ctx, clock.Now()) || m.Tick(ctx, clock.Now()) {
		t.Fatal("Tick must record the change once")
	}

	a.remove(typeSecurityGroup, "sg-1")

	items, _, err := m.GetResourceConfigHistory(ctx, typeSecurityGroup, "sg-1", driver.Page{})
	if err != nil || len(items) != 3 {
		t.Fatalf("history: %d items, %v", len(items), err)
	}

	for i, want := range []string{driver.ItemStatusDeleted, driver.ItemStatusOK, driver.ItemStatusDiscovered} {
		if items[i].ConfigurationState != want {
			t.Errorf("item %d is %s, want %s", i, items[i].ConfigurationState, want)
		}
	}

	if keys, _, _ := m.ListDiscoveredResources(ctx, "", nil, driver.Page{}); len(keys) != 0 {
		t.Fatalf("a deleted resource is still listed: %v", keys)
	}

	var kinds []string
	for _, e := range a.take(eventItemChange) {
		kinds = append(kinds, e["configurationItemDiff"].(map[string]any)["changeType"].(string))
	}

	if got := strings.Join(kinds, ","); got != "CREATE,UPDATE,DELETE" {
		t.Fatalf("change events: %s", got)
	}
}

func TestStoppedRecorderRecordsNothing(t *testing.T) {
	m, a, _ := newAccount(t)
	ctx := context.Background()

	startRecorder(t, m, "")

	if err := m.StopConfigurationRecorder(ctx, "default"); err != nil {
		t.Fatal(err)
	}

	a.set(securityGroup("sg-1", nil))

	if keys, _, _ := m.ListDiscoveredResources(ctx, "", nil, driver.Page{}); len(keys) != 0 {
		t.Fatalf("a stopped recorder recorded %v", keys)
	}
}

func TestRecordingGroupStrategies(t *testing.T) {
	types := []string{typeSecurityGroup, typeBucket, "AWS::IAM::Role"}

	cases := map[string]struct {
		group *driver.RecordingGroup
		want  int
	}{
		"default skips global IAM types": {nil, 2},
		"all with global types":          {&driver.RecordingGroup{AllSupported: true, IncludeGlobalResourceTypes: true}, 3},
		"inclusion":                      {&driver.RecordingGroup{ResourceTypes: []string{typeBucket}}, 1},
		"exclusion": {&driver.RecordingGroup{
			RecordingStrategy: strategyExclusion, ExclusionByResources: []string{typeBucket},
		}, 2},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			m, a, _ := newAccount(t)
			ctx := context.Background()

			for _, typ := range types {
				a.set(driver.ConfigurationItem{ResourceType: typ, ResourceID: "r", Configuration: "{}"})
			}

			startRecorder(t, m, "")

			if err := m.PutConfigurationRecorder(ctx, driver.ConfigurationRecorder{
				Name: "default", RoleARN: "arn:aws:iam::123456789012:role/config", RecordingGroup: tc.group,
			}); err != nil {
				t.Fatal(err)
			}

			// The default group recorded two types already; look at a fresh change.
			for _, typ := range types {
				a.set(driver.ConfigurationItem{ResourceType: typ, ResourceID: "new", Configuration: "{}"})
			}

			keys, _, err := m.ListDiscoveredResources(ctx, "", []string{"new"}, driver.Page{})
			if err != nil || len(keys) != tc.want {
				t.Fatalf("recorded %v (%v), want %d", keys, err, tc.want)
			}
		})
	}
}

func TestManagedRuleFollowsTheResource(t *testing.T) {
	m, a, _ := newAccount(t)
	ctx := context.Background()

	a.set(securityGroup("sg-1", nil, "0.0.0.0/0"))
	a.set(securityGroup("sg-2", nil, "10.0.0.0/8"))
	startRecorder(t, m, "arn:aws:sns:us-east-1:123456789012:cfg")

	if err := m.PutConfigRule(ctx, managed("ssh", "INCOMING_SSH_DISABLED", "")); err != nil {
		t.Fatal(err)
	}

	if got := ruleCompliance(t, m, "ssh"); got != driver.ComplianceNonCompliant {
		t.Fatalf("compliance %s", got)
	}

	bad, _, _ := m.GetComplianceDetailsByConfigRule(ctx, "ssh", driver.Page{Filter: &driver.Filter{ComplianceTypes: []string{driver.ComplianceNonCompliant}}})
	if len(bad) != 1 || bad[0].ComplianceResourceID != "sg-1" || bad[0].ConfigRuleName != "ssh" || bad[0].Annotation == "" {
		t.Fatalf("non-compliant details: %+v", bad)
	}

	a.take(eventComplianceChange)
	a.set(securityGroup("sg-1", nil))

	if got := ruleCompliance(t, m, "ssh"); got != driver.ComplianceCompliant {
		t.Fatalf("compliance after the fix: %s", got)
	}

	evs := a.take(eventComplianceChange)
	if len(evs) != 1 || evs[0]["oldEvaluationResult"].(map[string]any)["complianceType"] != "NON_COMPLIANT" ||
		evs[0]["newEvaluationResult"].(map[string]any)["complianceType"] != "COMPLIANT" {
		t.Fatalf("compliance events: %v", evs)
	}

	if len(a.mails) == 0 || a.mails[0].TopicID != "cfg" || !strings.Contains(a.mails[0].Message, "ItemChange") {
		t.Fatalf("no notification on the topic: %+v", a.mails)
	}

	a.remove(typeSecurityGroup, "sg-1")
	a.remove(typeSecurityGroup, "sg-2")

	if got := ruleCompliance(t, m, "ssh"); got != driver.ComplianceInsufficientData {
		t.Fatalf("compliance with no resources: %s", got)
	}
}

func TestUnsupportedRuleStaysUnevaluated(t *testing.T) {
	m, a, _ := newAccount(t)
	ctx := context.Background()

	a.set(securityGroup("sg-1", nil))
	startRecorder(t, m, "")

	if err := m.PutConfigRule(ctx, managed("root", "ROOT_ACCOUNT_MFA_ENABLED", "")); err != nil {
		t.Fatal(err)
	}

	if err := m.StartConfigRulesEvaluation(ctx, []string{"root"}); err != nil {
		t.Fatal(err)
	}

	if got := ruleCompliance(t, m, "root"); got != driver.ComplianceInsufficientData {
		t.Fatalf("an unsupported rule reports %s", got)
	}

	rules, _, _ := m.DescribeConfigRules(ctx, []string{"root"}, driver.Page{})
	if !rules[0].LastSuccessfulEval.IsZero() {
		t.Fatal("an unsupported rule claims an evaluation")
	}
}

func TestStartEvaluationRefreshesResults(t *testing.T) {
	m, a, clock := newAccount(t)
	ctx := context.Background()

	a.set(securityGroup("sg-1", nil))
	startRecorder(t, m, "")

	if err := m.PutConfigRule(ctx, managed("ssh", "INCOMING_SSH_DISABLED", "")); err != nil {
		t.Fatal(err)
	}

	clock.Advance(time.Hour)

	if err := m.StartConfigRulesEvaluation(ctx, []string{"ssh"}); err != nil {
		t.Fatal(err)
	}

	got, _, _ := m.GetComplianceDetailsByConfigRule(ctx, "ssh", driver.Page{})
	if len(got) != 1 || !got[0].OrderingTimestamp.Equal(clock.Now()) {
		t.Fatalf("results were not refreshed: %+v", got)
	}
}

func TestManagedRuleParameters(t *testing.T) {
	m := newMock(t)

	for name, r := range map[string]driver.ConfigRule{
		"not json": managed("r", "REQUIRED_TAGS", "{"),
		"unknown":  managed("r", "INCOMING_SSH_DISABLED", `{"nope":"1"}`),
		"missing":  managed("r", "DESIRED_INSTANCE_TYPE", ""),
		"mistyped": managed("r", "RESTRICTED_INCOMING_TRAFFIC", `{"blockedPort1":"ssh"}`),
	} {
		if got := apiException(t, m.PutConfigRule(context.Background(), r)); got != driver.ExInvalidParameterValue {
			t.Errorf("%s: %s", name, got)
		}
	}
}

func item(typ, config string, extra map[string]string) *driver.ConfigurationItem {
	return &driver.ConfigurationItem{ResourceType: typ, ResourceID: "r", Configuration: config, SupplementaryConfig: extra}
}

func TestManagedRuleChecks(t *testing.T) {
	const (
		ok  = driver.ComplianceCompliant
		bad = driver.ComplianceNonCompliant
		na  = driver.ComplianceNotApplicable
	)

	extra := func(k, v string) map[string]string { return map[string]string{k: v} }
	tagged := item(typeInstance, "{}", nil)
	tagged.Tags = map[string]string{"env": "dev"}

	cases := []struct {
		rule, params string
		item         *driver.ConfigurationItem
		want         string
	}{
		{"REQUIRED_TAGS", `{"tag1Key":"env"}`, tagged, ok},
		{"REQUIRED_TAGS", `{"tag1Key":"env","tag1Value":"prod,stage"}`, tagged, bad},
		{"REQUIRED_TAGS", `{"tag1Key":"team"}`, tagged, bad},
		{"DYNAMODB_PITR_ENABLED", "", item(typeTable, "{}", extra("ContinuousBackupsDescription",
			`{"pointInTimeRecoveryDescription":{"pointInTimeRecoveryStatus":"ENABLED"}}`)), ok},
		{"DYNAMODB_PITR_ENABLED", "", item(typeTable, "{}", nil), ""},
		{"SNS_ENCRYPTED_KMS", "", item(typeTopic, `{"KmsMasterKeyId":""}`, nil), bad},
		{"SNS_ENCRYPTED_KMS", "", item(typeTopic, `{"KmsMasterKeyId":"k"}`, nil), ok},
		{"LAMBDA_INSIDE_VPC", "", item(typeFunction, `{"vpcConfig":null}`, nil), bad},
		{"LAMBDA_INSIDE_VPC", "", item(typeFunction, `{"vpcConfig":{"subnetIds":["s"]}}`, nil), ok},
		{"LAMBDA_DLQ_CHECK", "", item(typeFunction, `{"deadLetterConfig":{"targetArn":"q"}}`, nil), ok},
		{"KMS_CMK_NOT_SCHEDULED_FOR_DELETION", "", item(typeKMSKey, `{"keyState":"PendingDeletion","keyManager":"CUSTOMER"}`, nil), bad},
		{"RESTRICTED_INCOMING_TRAFFIC", "", item(typeSecurityGroup,
			`{"ipPermissions":[{"ipProtocol":"-1","ipv6Ranges":[{"cidrIpv6":"::/0"}]}]}`, nil), bad},
		{"RESTRICTED_INCOMING_TRAFFIC", "", item(typeSecurityGroup,
			`{"ipPermissions":[{"ipProtocol":"udp","fromPort":0,"toPort":65535,"ipv4Ranges":[{"cidrIp":"0.0.0.0/0"}]}]}`, nil), ok},
		{"VPC_DEFAULT_SECURITY_GROUP_CLOSED", "", item(typeSecurityGroup, `{"groupName":"web"}`, nil), na},
		{"VPC_DEFAULT_SECURITY_GROUP_CLOSED", "", item(typeSecurityGroup, `{"groupName":"default"}`, nil), ok},
		{"ENCRYPTED_VOLUMES", "", item(typeVolume, `{"encrypted":false,"attachments":[]}`, nil), na},
		{"ENCRYPTED_VOLUMES", "", item(typeVolume, `{"encrypted":false,"attachments":[{}]}`, nil), bad},
		{"EC2_VOLUME_INUSE_CHECK", "", item(typeVolume, `{"attachments":[]}`, nil), bad},
		{"EIP_ATTACHED", "", item(typeEIP, `{"instanceId":"i-1"}`, nil), ok},
		{"EC2_IMDSV2_CHECK", "", item(typeInstance, `{"metadataOptions":{"httpTokens":"optional"}}`, nil), bad},
		{"EC2_INSTANCE_NO_PUBLIC_IP", "", item(typeInstance, `{"publicIpAddress":"1.2.3.4"}`, nil), bad},
		{"DESIRED_INSTANCE_TYPE", `{"instanceType":"t3.micro, t3.small"}`, item(typeInstance, `{"instanceType":"t3.small"}`, nil), ok},
		{"INSTANCES_IN_VPC", `{"vpcId":"vpc-2"}`, item(typeInstance, `{"vpcId":"vpc-1"}`, nil), bad},
		{"S3_BUCKET_VERSIONING_ENABLED", "", item(typeBucket, "{}", extra("BucketVersioningConfiguration", `{"status":"Suspended"}`)), bad},
		{"S3_BUCKET_LEVEL_PUBLIC_ACCESS_PROHIBITED", "", item(typeBucket, "{}", extra("PublicAccessBlockConfiguration", "null")), bad},
		{"S3_BUCKET_LEVEL_PUBLIC_ACCESS_PROHIBITED", `{"excludedPublicBuckets":"r"}`, item(typeBucket, "{}", nil), ok},
		{"S3_BUCKET_LOGGING_ENABLED", "", item(typeBucket, "{}",
			extra("BucketLoggingConfiguration", `{"destinationBucketName":"logs"}`)), ok},
		{"RDS_STORAGE_ENCRYPTED", "", item(typeDBInstance, `{"storageEncrypted":true}`, nil), ok},
		{"RDS_INSTANCE_PUBLIC_ACCESS_CHECK", "", item(typeDBInstance, `{"publiclyAccessible":true}`, nil), bad},
		{"RDS_MULTI_AZ_SUPPORT", "", item(typeDBInstance, `{"engine":"aurora-mysql"}`, nil), na},
		{"DB_INSTANCE_BACKUP_ENABLED", `{"backupRetentionMinimum":"7"}`, item(typeDBInstance, `{"backupRetentionPeriod":3}`, nil), bad},
		{"RDS_INSTANCE_DELETION_PROTECTION_ENABLED", "", item(typeDBInstance, `{"engine":"mysql","deletionProtection":true}`, nil), ok},
	}

	rules := managedRules()

	for _, tc := range cases {
		params, err := ruleParameters(tc.params)
		if err != nil {
			t.Fatal(err)
		}

		if got := rules[tc.rule].check(&ruleInput{item: tc.item, params: params}); got.compliance != tc.want {
			t.Errorf("%s %s on %s: %q, want %q", tc.rule, tc.params, tc.item.Configuration, got.compliance, tc.want)
		}
	}
}

const packTemplate = `
Parameters:
  Tag:
    Type: String
    Default: owner
Resources:
  Ssh:
    Type: AWS::Config::ConfigRule
    Properties:
      ConfigRuleName: no-ssh
      Source: {Owner: AWS, SourceIdentifier: INCOMING_SSH_DISABLED}
  Tags:
    Type: AWS::Config::ConfigRule
    Properties:
      ConfigRuleName: tagged
      InputParameters:
        tag1Key: !Ref Tag
      Source: {Owner: AWS, SourceIdentifier: REQUIRED_TAGS}
  Fix:
    Type: AWS::Config::RemediationConfiguration
    Properties:
      ConfigRuleName: !Ref Ssh
      TargetType: SSM_DOCUMENT
      TargetId: AWS-DisablePublicAccessForSecurityGroup
`

func onePack(t *testing.T, m *Mock) driver.ConformancePack {
	t.Helper()

	packs, _, err := m.GetConformancePackComplianceSummary(context.Background(), []string{"p"}, driver.Page{})
	if err != nil || len(packs) != 1 {
		t.Fatalf("summary: %v %v", packs, err)
	}

	return packs[0]
}

func TestConformancePackDeploysItsRules(t *testing.T) {
	m, a, _ := newAccount(t)
	ctx := context.Background()

	a.set(securityGroup("sg-1", map[string]string{"owner": "x"}, "0.0.0.0/0"))
	startRecorder(t, m, "")

	if _, err := m.PutConformancePack(ctx, driver.ConformancePack{ConformancePackName: "p", TemplateBody: packTemplate}); err != nil {
		t.Fatal(err)
	}

	p := onePack(t, m)
	if p.Compliance != driver.ComplianceNonCompliant || p.Score != "50.00" || p.CompliantRuleCount != 1 {
		t.Fatalf("pack %s score %s: %+v", p.Compliance, p.Score, p)
	}

	ssh := p.Rules["no-ssh"]
	if !strings.HasPrefix(ssh, "no-ssh-conformance-pack-") {
		t.Fatalf("deployed rule name %q", ssh)
	}

	if rem, _ := m.DescribeRemediationConfigurations(ctx, []string{ssh}); len(rem) != 1 {
		t.Fatalf("remediation: %v", rem)
	}

	if got := apiException(t, m.DeleteConfigRule(ctx, ssh)); got != driver.ExResourceInUse {
		t.Errorf("deleting a pack rule: %s", got)
	}

	if got := apiException(t, m.PutConfigRule(ctx, managed(ssh, "EIP_ATTACHED", ""))); got != driver.ExResourceInUse {
		t.Errorf("changing a pack rule: %s", got)
	}

	bad, _, err := m.GetConformancePackComplianceDetails(ctx, "p", driver.Page{
		Filter: &driver.Filter{Pack: driver.ComplianceFilter{ComplianceType: driver.ComplianceNonCompliant}},
	})
	if err != nil || len(bad) != 1 || bad[0].ConfigRuleName != ssh {
		t.Fatalf("details: %+v %v", bad, err)
	}

	// The update keeps the shared rule, and drops the other with its results.
	only := packTemplate[:strings.Index(packTemplate, "  Tags:")]
	if _, err := m.PutConformancePack(ctx, driver.ConformancePack{ConformancePackName: "p", TemplateBody: only}); err != nil {
		t.Fatal(err)
	}

	if p := onePack(t, m); len(p.Rules) != 1 || p.Rules["no-ssh"] != ssh || p.Score != "0.00" {
		t.Fatalf("after the update: %+v", p)
	}

	if err := m.DeleteConformancePack(ctx, "p"); err != nil {
		t.Fatal(err)
	}

	if rules, _, _ := m.DescribeConfigRules(ctx, nil, driver.Page{}); len(rules) != 0 {
		t.Fatalf("rules left behind: %v", rules)
	}
}

func TestConformancePackTemplateErrorsChangeNothing(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	rule := func(props string) string {
		return `{"Resources":{"R":{"Type":"AWS::Config::ConfigRule","Properties":{` + props + `}}}}`
	}

	for name, body := range map[string]string{
		"other type":    `{"Resources":{"B":{"Type":"AWS::S3::Bucket","Properties":{}}}}`,
		"no source":     rule(`"ConfigRuleName":"r"`),
		"bad reference": rule(`"ConfigRuleName":{"Ref":"Nope"},"Source":{"Owner":"AWS","SourceIdentifier":"X"}`),
		"no value": `{"Parameters":{"P":{"Type":"String"}},"Resources":{"R":{"Type":"AWS::Config::ConfigRule",` +
			`"Properties":{"Source":{"Owner":"AWS","SourceIdentifier":"X"}}}}}`,
		"content after the object": rule(`"Source":{"Owner":"AWS","SourceIdentifier":"X"}`) + `{}`,
		"object as a parameter": rule(`"Source":{"Owner":"AWS","SourceIdentifier":"REQUIRED_TAGS"},` +
			`"InputParameters":{"tag1Key":{"a":"b"}}`),
		"no target type":     strings.Replace(packTemplate, "      TargetType: SSM_DOCUMENT\n", "", 1),
		"attempts no number": packTemplate + "      MaximumAutomaticAttempts: many\n",
		"too many attempts":  packTemplate + "      MaximumAutomaticAttempts: 26\n",
		"retry of zero":      packTemplate + "      RetryAttemptSeconds: 0\n",
		"too large":          rule(`"Description":"` + strings.Repeat("x", maxTemplateBody) + `"`),
	} {
		_, err := m.PutConformancePack(ctx, driver.ConformancePack{ConformancePackName: "p", TemplateBody: body})
		if got := apiException(t, err); got != driver.ExConformancePackTemplateValidation {
			t.Errorf("%s: %s (%v)", name, got, err)
		}
	}

	_, err := m.PutConformancePack(ctx, driver.ConformancePack{
		ConformancePackName: "p", TemplateBody: packTemplate, InputParameters: map[string]string{"Nope": "1"},
	})
	if got := apiException(t, err); got != driver.ExConformancePackTemplateValidation {
		t.Errorf("unknown parameter: %s", got)
	}

	if m.packs.Len() != 0 || m.rules.Len() != 0 {
		t.Fatal("a rejected pack left state behind")
	}
}

func TestDeliverConfigSnapshot(t *testing.T) {
	m, a, _ := newAccount(t)
	ctx := context.Background()

	putRecorder(t, m, "default")
	putChannel(t, m, "default")

	if _, err := m.DeliverConfigSnapshot(ctx, "nope"); apiException(t, err) != driver.ExNoSuchDeliveryChannel {
		t.Errorf("unknown channel: %v", err)
	}

	if _, err := m.DeliverConfigSnapshot(ctx, "default"); apiException(t, err) != driver.ExNoRunningConfigurationRecorder {
		t.Errorf("stopped recorder: %v", err)
	}

	a.set(securityGroup("sg-1", nil))
	startRecorder(t, m, "arn:aws:sns:us-east-1:123456789012:cfg")

	id, err := m.DeliverConfigSnapshot(ctx, "default")
	if err != nil {
		t.Fatal(err)
	}

	key := "bkt/cfg/AWSLogs/" + m.opts.AccountID + "/Config/" + m.opts.Region + "/2026/3/4/ConfigSnapshot/" +
		m.opts.AccountID + "_Config_" + m.opts.Region + "_ConfigSnapshot_20260304T050607Z_" + id + ".json.gz"

	zr, err := gzip.NewReader(bytes.NewReader(a.files[key]))
	if err != nil {
		t.Fatalf("no snapshot at %s: %v", key, err)
	}

	var file struct {
		ConfigSnapshotID   string
		ConfigurationItems []struct{ ResourceID string }
	}
	if err := json.NewDecoder(zr).Decode(&file); err != nil {
		t.Fatal(err)
	}

	if file.ConfigSnapshotID != id || len(file.ConfigurationItems) != 1 || file.ConfigurationItems[0].ResourceID != "sg-1" {
		t.Fatalf("snapshot: %+v", file)
	}

	if evs := a.take(eventSnapshotDelivery); len(evs) != 2 || evs[1]["messageType"] != snapshotCompleted {
		t.Fatalf("delivery events: %v", evs)
	}

	a.putErr = cerrors.New(cerrors.NotFound, "no bucket")

	if _, err := m.DeliverConfigSnapshot(ctx, "default"); err != nil {
		t.Fatalf("a failed delivery must not fail the call: %v", err)
	}

	st, _ := m.DescribeDeliveryChannelStatus(ctx, nil)
	if d := st[0].SnapshotDelivery; d == nil || d.LastStatus != driver.DeliveryFailure || d.LastErrorCode == "" || d.LastSuccessfulTime.IsZero() {
		t.Fatalf("status after a failure: %+v", d)
	}

	if st[0].LastStatus != driver.DeliverySuccess {
		t.Errorf("stream status %q", st[0].LastStatus)
	}
}

func TestNotificationFailureIsReported(t *testing.T) {
	m, a, _ := newAccount(t)

	startRecorder(t, m, "arn:aws:sns:us-east-1:123456789012:gone")
	a.set(securityGroup("sg-1", nil))
	m.Tick(context.Background(), time.Time{})

	st, _ := m.DescribeDeliveryChannelStatus(context.Background(), nil)
	if st[0].LastStatus != driver.DeliveryFailure || st[0].StreamErrorCode == "" {
		t.Fatalf("stream status: %+v", st[0])
	}
}

func TestDeliveryChannelWithoutBucket(t *testing.T) {
	m := newMock(t)
	putRecorder(t, m, "default")

	err := m.PutDeliveryChannel(context.Background(), driver.DeliveryChannel{Name: "default"})
	if got := apiException(t, err); got != driver.ExInvalidParameterValue {
		t.Fatalf("missing bucket: %s", got)
	}
}

func TestLatestEvaluationSupersedes(t *testing.T) {
	m, a, clock := newAccount(t)
	ctx := context.Background()

	if err := m.PutConfigRule(ctx, driver.ConfigRule{
		ConfigRuleName: "c", Source: &driver.RuleSource{Owner: "CUSTOM_LAMBDA", SourceIdentifier: "arn"},
	}); err != nil {
		t.Fatal(err)
	}

	report := func(compliance string, at time.Time) {
		t.Helper()

		if err := m.PutExternalEvaluation(ctx, "c", driver.Evaluation{
			ComplianceResourceType: typeBucket, ComplianceResourceID: "b", ComplianceType: compliance, OrderingTimestamp: at,
		}); err != nil {
			t.Fatal(err)
		}
	}

	report(driver.ComplianceNonCompliant, clock.Now())
	report(driver.ComplianceCompliant, clock.Now().Add(time.Second))
	report(driver.ComplianceNonCompliant, clock.Now().Add(-time.Hour))

	if got, _, _ := m.GetComplianceDetailsByConfigRule(ctx, "c", driver.Page{}); len(got) != 1 {
		t.Fatalf("evaluations: %+v", got)
	}

	if got := ruleCompliance(t, m, "c"); got != driver.ComplianceCompliant {
		t.Fatalf("compliance %s", got)
	}

	if evs := a.take(eventComplianceChange); len(evs) != 2 {
		t.Fatalf("%d compliance events, want 2", len(evs))
	}
}

func TestSnapshotKeepsRecordedState(t *testing.T) {
	m, a, _ := newAccount(t)
	ctx := context.Background()

	a.set(securityGroup("sg-1", map[string]string{"owner": "x"}, "0.0.0.0/0"))
	startRecorder(t, m, "")

	if _, err := m.PutConformancePack(ctx, driver.ConformancePack{ConformancePackName: "p", TemplateBody: packTemplate}); err != nil {
		t.Fatal(err)
	}

	a.set(securityGroup("sg-1", map[string]string{"owner": "y"}, "0.0.0.0/0"))
	m.Tick(ctx, time.Time{})

	data, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	n, b, _ := newAccount(t)
	b.items = a.items

	if err := n.Restore(ctx, data); err != nil {
		t.Fatal(err)
	}

	if p, q := onePack(t, m), onePack(t, n); q.Score != p.Score || q.Rules["no-ssh"] != p.Rules["no-ssh"] {
		t.Fatalf("restored pack %+v, want %+v", q, p)
	}

	items, _, err := n.GetResourceConfigHistory(ctx, typeSecurityGroup, "sg-1", driver.Page{})
	if err != nil || len(items) != 2 {
		t.Fatalf("restored history: %d items, %v", len(items), err)
	}

	// An unchanged account is not a change.
	if evs := b.take(eventItemChange); len(evs) != 0 {
		t.Fatalf("restore produced changes: %v", evs)
	}
}

func TestConcurrentRecordingAndRules(t *testing.T) {
	m, a, _ := newAccount(t)
	ctx := context.Background()

	startRecorder(t, m, "arn:aws:sns:us-east-1:123456789012:cfg")

	var wg sync.WaitGroup

	for w := range 4 {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for i := range 20 {
				a.set(securityGroup("sg-"+string(rune('a'+w)), map[string]string{"n": string(rune('a' + i))}, "0.0.0.0/0"))
				_ = m.PutConfigRule(ctx, managed("ssh", "INCOMING_SSH_DISABLED", ""))
				_, _ = m.PutConformancePack(ctx, driver.ConformancePack{ConformancePackName: "p", TemplateBody: packTemplate})
				_, _, _ = m.DescribeComplianceByResource(ctx, "", "", driver.Page{})
				_ = m.StartConfigRulesEvaluation(ctx, []string{"ssh"})
				_, _ = m.DeliverConfigSnapshot(ctx, "default")
				_ = m.DeleteConformancePack(ctx, "p")
			}
		}()
	}

	wg.Wait()

	got, _, _ := m.GetComplianceDetailsByConfigRule(ctx, "ssh", driver.Page{})
	if len(got) != 4 {
		t.Fatalf("%d evaluations, want 4", len(got))
	}
}

// within fails the test when fn takes too long, as it does when a lock is taken
// twice.
func within(t *testing.T, fn func()) {
	t.Helper()

	done := make(chan struct{})

	go func() {
		defer close(done)
		fn()
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the read hangs")
	}
}

// TestInventoryMayReadConfig lists an inventory that reads Config itself, as the
// target of an event published by the listing does.
func TestInventoryMayReadConfig(t *testing.T) {
	m, a, _ := newAccount(t)
	ctx := context.Background()

	startRecorder(t, m, "")
	a.set(securityGroup("sg-1", nil))

	nested := false

	m.SetInventory(func(ctx context.Context) ([]driver.ConfigurationItem, error) {
		if !nested {
			nested = true

			if keys, _, err := m.ListDiscoveredResources(ctx, "", nil, driver.Page{}); err != nil || len(keys) != 1 {
				t.Errorf("nested read: %v, %v", keys, err)
			}
		}

		return a.list(ctx)
	})

	within(t, func() {
		if keys, _, err := m.ListDiscoveredResources(ctx, "", nil, driver.Page{}); err != nil || len(keys) != 1 {
			t.Errorf("read: %v, %v", keys, err)
		}
	})

	if n := len(a.take(eventItemChange)); n != 1 {
		t.Errorf("%d change events, want 1", n)
	}
}

// TestOverlappingReadsKeepTheNewest overlaps two reads of the inventory, one of
// which does not see the new resource yet. That one must not record a deletion,
// whether it started first or last.
func TestOverlappingReadsKeepTheNewest(t *testing.T) {
	sg := securityGroup("sg-1", nil)
	tests := map[string]struct {
		first, second []driver.ConfigurationItem
		finish        []int // the order the two reads return in
		reads         int32 // a dropped read is not repeated, an uncertain one is
	}{
		"older read returns last":            {second: []driver.ConfigurationItem{sg}, finish: []int{1, 0}, reads: 2},
		"older read lists the resource last": {first: []driver.ConfigurationItem{sg}, finish: []int{0, 1}, reads: 3},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			m, _, _ := newAccount(t)
			ctx := context.Background()

			startRecorder(t, m, "")

			views := [][]driver.ConfigurationItem{tc.first, tc.second}
			started := make(chan struct{})
			release := []chan struct{}{make(chan struct{}), make(chan struct{})}
			done := []chan struct{}{make(chan struct{}), make(chan struct{})}

			var calls atomic.Int32

			m.SetInventory(func(context.Context) ([]driver.ConfigurationItem, error) {
				n := int(calls.Add(1)) - 1
				if n >= len(views) {
					return []driver.ConfigurationItem{copyItem(&sg)}, nil
				}

				started <- struct{}{}
				<-release[n]

				return views[n], nil
			})

			within(t, func() {
				for i := range views {
					go func() {
						defer close(done[i])
						m.syncResources(ctx)
					}()
					<-started
				}

				for _, i := range tc.finish {
					close(release[i])
					<-done[i]
				}
			})

			past, _ := m.history.Get(resourceKey(typeSecurityGroup, "sg-1"))
			if len(past) != 1 || past[0].ConfigurationState != driver.ItemStatusDiscovered {
				t.Fatalf("history %+v, want only the discovery", past)
			}

			if n := calls.Load(); n != tc.reads {
				t.Errorf("the inventory was read %d times, want %d", n, tc.reads)
			}
		})
	}
}
