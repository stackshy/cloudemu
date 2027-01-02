package configservice

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/services/configservice/driver"
)

func filtered(f driver.ComplianceFilter) driver.Page {
	return driver.Page{Filter: &driver.Filter{Pack: f}}
}

func putPack(t *testing.T, m *Mock, pack driver.ConformancePack) {
	t.Helper()

	pack.ConformancePackName = "p"
	if _, err := m.PutConformancePack(context.Background(), pack); err != nil {
		t.Fatal(err)
	}
}

func TestEmptyTemplateObjectKeepsThePack(t *testing.T) {
	m, _, _ := newAccount(t)
	body := packTemplate
	m.SetTemplateFetcher(func(context.Context, string, string) ([]byte, error) { return []byte(body), nil })

	pack := driver.ConformancePack{TemplateS3URI: "s3://bkt/pack.yaml"}
	putPack(t, m, pack)

	pack.ConformancePackName = "p"

	for _, body = range []string{"", " \n"} {
		_, err := m.PutConformancePack(context.Background(), pack)
		if got := apiException(t, err); got != driver.ExConformancePackTemplateValidation {
			t.Errorf("template %q: %s", body, got)
		}
	}

	if m.rules.Len() != 2 {
		t.Fatalf("the pack has %d rules left", m.rules.Len())
	}
}

func TestPackDoesNotTakeOverARule(t *testing.T) {
	m, _, _ := newAccount(t)
	ctx := context.Background()
	startRecorder(t, m, "")

	only := packTemplate[:strings.Index(packTemplate, "  Tags:")]
	putPack(t, m, driver.ConformancePack{TemplateBody: only})

	mine := "tagged-" + onePack(t, m).ConformancePackID
	if err := m.PutConfigRule(ctx, managed(mine, "EIP_ATTACHED", "")); err != nil {
		t.Fatal(err)
	}

	_, err := m.PutConformancePack(ctx, driver.ConformancePack{ConformancePackName: "p", TemplateBody: packTemplate})
	if got := apiException(t, err); got != driver.ExConformancePackTemplateValidation {
		t.Errorf("colliding name: %s", got)
	}

	if err := m.DeleteConformancePack(ctx, "p"); err != nil {
		t.Fatal(err)
	}

	rules, _, err := m.DescribeConfigRules(ctx, []string{mine}, driver.Page{})
	if err != nil || rules[0].Source.SourceIdentifier != "EIP_ATTACHED" {
		t.Fatalf("the account's own rule: %+v %v", rules, err)
	}
}

func TestPackRemediationCannotBeReplaced(t *testing.T) {
	m, _, _ := newAccount(t)
	ctx := context.Background()
	startRecorder(t, m, "")
	putPack(t, m, driver.ConformancePack{TemplateBody: packTemplate})

	ssh := onePack(t, m).Rules["no-ssh"]
	_, err := m.PutRemediationConfigurations(ctx, []driver.RemediationConfiguration{{
		ConfigRuleName: ssh, TargetType: remediationTarget, TargetID: "Mine",
	}})

	if got := apiException(t, err); got != driver.ExInvalidParameterValue {
		t.Errorf("replacing a pack remediation: %s", got)
	}

	if got := apiException(t, m.DeleteRemediationConfiguration(ctx, ssh, "")); got != driver.ExResourceInUse {
		t.Errorf("deleting a pack remediation: %s", got)
	}

	rem, _ := m.DescribeRemediationConfigurations(ctx, []string{ssh})
	if len(rem) != 1 || rem[0].TargetID != "AWS-DisablePublicAccessForSecurityGroup" {
		t.Fatalf("remediation: %+v", rem)
	}
}

func TestAggregateKeysOfOtherSources(t *testing.T) {
	m, a, _ := newAccount(t)
	ctx := context.Background()

	a.set(securityGroup("sg-1", nil))
	startRecorder(t, m, "")

	if _, err := m.PutConfigurationAggregator(ctx, driver.ConfigurationAggregator{
		Name:           "agg",
		AccountSources: []driver.AccountAggregationSource{{AccountIDs: []string{m.opts.AccountID}, AllAwsRegions: true}},
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := m.PutAggregationAuthorization(ctx, m.opts.AccountID, m.opts.Region, nil); err != nil {
		t.Fatal(err)
	}

	key := func(account, region string) driver.ResourceKey {
		return driver.ResourceKey{ResourceType: typeSecurityGroup, ResourceID: "sg-1", SourceAccountID: account, SourceRegion: region}
	}
	local, unnamed := key(m.opts.AccountID, m.opts.Region), key("", "")
	otherAccount, otherRegion := key("999999999999", m.opts.Region), key(m.opts.AccountID, "eu-west-1")

	found, rest, err := m.BatchGetAggregateResourceConfig(ctx, "agg", []driver.ResourceKey{local, otherAccount, otherRegion, unnamed})
	if err != nil || len(found) != 2 || !slices.Equal(rest, []driver.ResourceKey{otherAccount, otherRegion}) {
		t.Fatalf("found %d, unprocessed %+v, %v", len(found), rest, err)
	}

	for _, k := range []driver.ResourceKey{local, unnamed} {
		if err := m.CheckAggregateResourceSource(ctx, "agg", &k); err != nil {
			t.Errorf("source %q %q: %v", k.SourceAccountID, k.SourceRegion, err)
		}
	}

	for _, k := range []driver.ResourceKey{otherAccount, otherRegion} {
		if got := apiException(t, m.CheckAggregateResourceSource(ctx, "agg", &k)); got != driver.ExResourceNotDiscovered {
			t.Errorf("source %q %q: %s", k.SourceAccountID, k.SourceRegion, got)
		}
	}

	if got := apiException(t, m.CheckAggregateResourceSource(ctx, "nope", &local)); got != driver.ExNoSuchConfigurationAggregator {
		t.Errorf("unknown aggregator: %s", got)
	}
}

// A capture time is good as both ends of a window, also when the clock has more
// than milliseconds.
func TestHistoryWindowTakesTheCaptureTime(t *testing.T) {
	m, a, clock := newAccount(t)
	ctx := context.Background()

	clock.Advance(123456789 * time.Nanosecond)
	a.set(securityGroup("sg-1", nil))
	startRecorder(t, m, "")

	items, _, err := m.GetResourceConfigHistory(ctx, typeSecurityGroup, "sg-1", driver.Page{})
	if err != nil || len(items) != 1 {
		t.Fatalf("history: %+v %v", items, err)
	}

	at := items[0].CaptureTime

	got, _, err := m.GetResourceConfigHistory(ctx, typeSecurityGroup, "sg-1",
		driver.Page{Filter: &driver.Filter{Window: driver.HistoryWindow{Earlier: at, Later: at}}})
	if err != nil || len(got) != 1 {
		t.Fatalf("window at %s: %+v %v", at, got, err)
	}
}

func TestPackComplianceFilters(t *testing.T) {
	m, a, _ := newAccount(t)
	ctx := context.Background()

	a.set(securityGroup("sg-1", nil))
	startRecorder(t, m, "")
	putPack(t, m, driver.ConformancePack{TemplateBody: packTemplate})

	_, _, err := m.GetConformancePackComplianceDetails(ctx, "p", filtered(driver.ComplianceFilter{ResourceIDs: []string{"sg-1"}}))
	if got := apiException(t, err); got != driver.ExInvalidParameterValue {
		t.Errorf("ids without a type: %s", got)
	}

	unknown := filtered(driver.ComplianceFilter{ConfigRuleNames: []string{"no-ssh"}})
	if _, _, err = m.GetConformancePackComplianceDetails(ctx, "p", unknown); apiException(t, err) != driver.ExNoSuchConfigRuleInConformancePack {
		t.Errorf("details of an unknown rule: %v", err)
	}

	if _, _, err = m.DescribeConformancePackCompliance(ctx, "p", unknown); apiException(t, err) != driver.ExNoSuchConfigRuleInConformancePack {
		t.Errorf("compliance of an unknown rule: %v", err)
	}

	got, _, err := m.GetConformancePackComplianceDetails(ctx, "p", filtered(driver.ComplianceFilter{
		ResourceIDs: []string{"sg-1"}, ResourceType: typeSecurityGroup, ConfigRuleNames: []string{onePack(t, m).Rules["no-ssh"]},
	}))
	if err != nil || len(got) != 1 {
		t.Errorf("a valid filter: %+v %v", got, err)
	}
}

func TestDetailsRefuseInsufficientData(t *testing.T) {
	m, _, _ := newAccount(t)
	ctx := context.Background()
	startRecorder(t, m, "")

	if err := m.PutConfigRule(ctx, managed("r", "EIP_ATTACHED", "")); err != nil {
		t.Fatal(err)
	}

	page := driver.Page{Filter: &driver.Filter{ComplianceTypes: []string{driver.ComplianceInsufficientData}}}
	if _, _, err := m.GetComplianceDetailsByConfigRule(ctx, "r", page); apiException(t, err) != driver.ExInvalidParameterValue {
		t.Errorf("by rule: %v", err)
	}

	if _, _, err := m.GetComplianceDetailsByResource(ctx, typeSecurityGroup, "sg-1", page); apiException(t, err) != driver.ExInvalidParameterValue {
		t.Errorf("by resource: %v", err)
	}

	if rules, _, err := m.DescribeComplianceByConfigRule(ctx, nil, page); err != nil || len(rules) != 1 {
		t.Errorf("the rule list takes it: %v %v", rules, err)
	}
}

func TestManagedRuleParameterValues(t *testing.T) {
	m, _, _ := newAccount(t)
	ctx := context.Background()
	startRecorder(t, m, "")

	for _, value := range []string{`{"a":1}`, `["a"]`, `null`} {
		err := m.PutConfigRule(ctx, managed("r", "REQUIRED_TAGS", `{"tag1Key":`+value+`}`))
		if got := apiException(t, err); got != driver.ExInvalidParameterValue {
			t.Errorf("tag1Key %s: %s", value, got)
		}
	}

	rule := managed("r", "DB_INSTANCE_BACKUP_ENABLED", `{"backupRetentionMinimum":" 7 "}`)
	db := item(typeDBInstance, `{"backupRetentionPeriod":3}`, nil)
	db.Discovered = true

	results, ok := checkItems(&rule, []driver.ConfigurationItem{*db}, time.Time{})
	if got := results[resourceKey(db.ResourceType, db.ResourceID)].ComplianceType; !ok || got != driver.ComplianceNonCompliant {
		t.Errorf("3 days against a padded minimum of 7: %q", got)
	}
}

// onEvent runs fn once, when the first event of a kind reaches the bus.
type onEvent struct {
	*account
	changeType string
	fn         func()
}

func (o *onEvent) PublishServiceEvent(ctx context.Context, source, detailType string, detail any, arns []string) {
	o.account.PublishServiceEvent(ctx, source, detailType, detail, arns)

	if d, ok := detail.(itemChangeDetail); ok && o.fn != nil && d.ConfigurationItemDiff.ChangeType == o.changeType {
		fn := o.fn
		o.fn = nil
		fn()
	}
}

func TestReportAfterADeletionSurvivesItsCleanup(t *testing.T) {
	m, a, clock := newAccount(t)
	ctx := context.Background()

	a.set(securityGroup("sg-1", nil))
	startRecorder(t, m, "")

	check := driver.ConfigRule{ConfigRuleName: "c", Source: &driver.RuleSource{Owner: "AWS", SourceIdentifier: processCheck}}
	if err := m.PutConfigRule(ctx, check); err != nil {
		t.Fatal(err)
	}

	report := func(compliance string) {
		if err := m.PutExternalEvaluation(ctx, "c", driver.Evaluation{
			ComplianceResourceType: typeSecurityGroup, ComplianceResourceID: "sg-1", ComplianceType: compliance,
		}); err != nil {
			t.Error(err)
		}
	}
	report(driver.ComplianceNonCompliant)

	m.SetEventPublisher(&onEvent{account: a, changeType: changeDelete, fn: func() {
		clock.Advance(time.Second)
		a.set(securityGroup("sg-1", map[string]string{"new": "1"}))
		m.Tick(ctx, time.Time{})
		report(driver.ComplianceCompliant)
	}})

	clock.Advance(time.Second)
	a.remove(typeSecurityGroup, "sg-1")
	m.Tick(ctx, time.Time{})

	if got := ruleCompliance(t, m, "c"); got != driver.ComplianceCompliant {
		t.Fatalf("the result for the new resource: %s", got)
	}

	a.remove(typeSecurityGroup, "sg-1")
	m.Tick(ctx, time.Time{})

	if got := ruleCompliance(t, m, "c"); got != driver.ComplianceInsufficientData {
		t.Fatalf("after the second deletion: %s", got)
	}
}

// swapStore replaces the delivery channel while a snapshot is being written.
type swapStore struct {
	*account
	swap func()
}

func (s *swapStore) PutObject(ctx context.Context, bucket, key string, data []byte, typ string, meta map[string]string) error {
	s.swap()

	return s.account.PutObject(ctx, bucket, key, data, typ, meta)
}

func TestDeliveryDoesNotReportOnAReplacedChannel(t *testing.T) {
	m, a, _ := newAccount(t)
	ctx := context.Background()
	startRecorder(t, m, "")

	m.SetSnapshotStore(&swapStore{account: a, swap: func() {
		if err := m.StopConfigurationRecorder(ctx, "default"); err != nil {
			t.Error(err)
		}

		if err := m.DeleteDeliveryChannel(ctx, "default"); err != nil {
			t.Error(err)
		}

		putChannel(t, m, "default")
	}})

	if _, err := m.DeliverConfigSnapshot(ctx, "default"); err != nil {
		t.Fatal(err)
	}

	st, _ := m.DescribeDeliveryChannelStatus(ctx, nil)
	if len(st) != 1 || st[0].SnapshotDelivery != nil {
		t.Fatalf("the new channel reports a delivery it never made: %+v", st)
	}
}

func TestSnapshotKeyKeepsThePrefix(t *testing.T) {
	m, _, _ := newAccount(t)

	for prefix, want := range map[string]string{"": "AWSLogs/", "a//b": "a//b/AWSLogs/", "/x": "/x/AWSLogs/"} {
		if got := m.snapshotKey(&driver.DeliveryChannel{S3KeyPrefix: prefix}, "id", m.now()); !strings.HasPrefix(got, want) {
			t.Errorf("prefix %q: %s", prefix, got)
		}
	}
}

func TestNotificationsStayOffSameNameTopics(t *testing.T) {
	for _, arn := range []string{"arn:aws:sns:eu-west-1:123456789012:cfg", "arn:aws:sns:us-east-1:999999999999:cfg"} {
		m, a, _ := newAccount(t)
		startRecorder(t, m, arn)
		a.set(securityGroup("sg-1", nil))
		m.Tick(context.Background(), time.Time{})

		st, _ := m.DescribeDeliveryChannelStatus(context.Background(), nil)
		if len(a.mails) != 0 || st[0].LastStatus != driver.DeliveryFailure {
			t.Errorf("%s: %d messages, status %s", arn, len(a.mails), st[0].LastStatus)
		}
	}
}

// A rule is evaluated from the first start of the recorder on, also when the
// account has nothing to evaluate and after the recorder stopped.
func TestRulesWaitForTheFirstStart(t *testing.T) {
	m, _, _ := newAccount(t)
	m.SetInventory(func(context.Context) ([]driver.ConfigurationItem, error) { return nil, nil })
	putRecorder(t, m, "default")

	ctx := context.Background()
	evaluated := func(name string) bool {
		rd, ok := m.rules.Get(name)
		return ok && !rd.rule.LastSuccessfulEval.IsZero()
	}

	if err := m.PutConfigRule(ctx, managed("before", "REQUIRED_TAGS", `{"tag1Key":"a"}`)); err != nil {
		t.Fatal(err)
	}

	if evaluated("before") {
		t.Error("the rule was evaluated before the recorder started")
	}

	startRecorder(t, m, "")

	if !evaluated("before") {
		t.Error("the rule was not evaluated when the recorder started")
	}

	if err := m.StopConfigurationRecorder(ctx, "default"); err != nil {
		t.Fatal(err)
	}

	if err := m.PutConfigRule(ctx, managed("after", "REQUIRED_TAGS", `{"tag1Key":"a"}`)); err != nil {
		t.Fatal(err)
	}

	if !evaluated("after") {
		t.Error("the rule was not evaluated after the recorder stopped")
	}
}

// A process check may report NOT_APPLICABLE, which the details of a pack leave out.
func TestPackDetailsLeaveOutNotApplicable(t *testing.T) {
	m, _, _ := newAccount(t)
	ctx := context.Background()

	startRecorder(t, m, "")
	putPack(t, m, driver.ConformancePack{TemplateBody: `
Resources:
  Check:
    Type: AWS::Config::ConfigRule
    Properties:
      ConfigRuleName: check
      Source: {Owner: AWS, SourceIdentifier: AWS_CONFIG_PROCESS_CHECK}
`})

	rule := onePack(t, m).Rules["check"]
	for id, compliance := range map[string]string{"sg-1": driver.ComplianceNotApplicable, "sg-2": driver.ComplianceCompliant} {
		if err := m.PutExternalEvaluation(ctx, rule, driver.Evaluation{
			ComplianceResourceType: typeSecurityGroup, ComplianceResourceID: id, ComplianceType: compliance,
			OrderingTimestamp: m.now(),
		}); err != nil {
			t.Fatal(err)
		}
	}

	got, _, err := m.GetConformancePackComplianceDetails(ctx, "p", driver.Page{})
	if err != nil || len(got) != 1 || got[0].ComplianceResourceID != "sg-2" {
		t.Errorf("pack details: %+v %v", got, err)
	}

	if got, _, err = m.GetComplianceDetailsByConfigRule(ctx, rule, driver.Page{}); err != nil || len(got) != 2 {
		t.Errorf("rule details: %+v %v", got, err)
	}
}

func TestExternalEvaluationNeedsAProcessCheck(t *testing.T) {
	m, _, _ := newAccount(t)
	ctx := context.Background()

	for name, src := range map[string]*driver.RuleSource{
		"managed": {Owner: "AWS", SourceIdentifier: "INCOMING_SSH_DISABLED"},
		"custom":  {Owner: "CUSTOM_LAMBDA", SourceIdentifier: "arn:aws:lambda:us-east-1:123456789012:function:f"},
		"policy":  {Owner: "CUSTOM_POLICY", CustomPolicyRuntime: "guard-2.x.x", PolicyText: "rule r { true }"},
	} {
		if err := m.PutConfigRule(ctx, driver.ConfigRule{ConfigRuleName: name, Source: src}); err != nil {
			t.Fatal(err)
		}

		err := m.PutExternalEvaluation(ctx, name, driver.Evaluation{
			ComplianceResourceType: typeSecurityGroup, ComplianceResourceID: "sg-1", ComplianceType: driver.ComplianceCompliant,
		})
		if got := apiException(t, err); got != driver.ExNoSuchConfigRule {
			t.Errorf("%s rule: %s", name, got)
		}

		if got := ruleCompliance(t, m, name); got != driver.ComplianceInsufficientData {
			t.Errorf("%s rule is %s after a refused result", name, got)
		}
	}
}
