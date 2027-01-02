package configservice

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/configservice/driver"
)

// serviceConformancePacks creates the rules a conformance pack deploys.
const serviceConformancePacks = "config-conforms.amazonaws.com"

// PutConfigRule creates or updates a config rule (upsert semantics matching real
// Config). A new rule is assigned an ARN, ID, and ACTIVE state; its compliance
// starts as INSUFFICIENT_DATA. A managed rule that is evaluated here is then
// evaluated against the recorded resources at once. A rule that belongs to a
// conformance pack can only be changed through the pack.
//
//nolint:gocritic // rule is the driver ConfigRule input, taken by value to match the driver API.
func (m *Mock) PutConfigRule(ctx context.Context, rule driver.ConfigRule) error {
	if err := validateRule(&rule); err != nil {
		return err
	}

	// createMu makes the limit check and the insert one step, and keeps a
	// conformance pack from changing the rule meanwhile.
	m.createMu.Lock()

	if existing, ok := m.rules.Get(rule.ConfigRuleName); ok && existing.packOwned() {
		m.createMu.Unlock()

		return packOwned(rule.ConfigRuleName)
	}

	if !m.rules.Has(rule.ConfigRuleName) && m.rules.Len() >= maxConfigRules {
		m.createMu.Unlock()

		return tagged(driver.ExMaxNumberOfConfigRulesExceeded, failedPreconditionCode,
			"an account supports at most %d config rules", maxConfigRules)
	}

	m.upsertRule(&rule)
	m.createMu.Unlock()

	m.syncResources(ctx)
	m.evaluateRules(ctx, []string{rule.ConfigRuleName}, true)

	return nil
}

func packOwned(name string) error {
	return resourceInUse("the config rule %q belongs to a conformance pack; change the pack instead", name)
}

// packOwned reports whether a conformance pack deployed the rule.
func (rd *ruleData) packOwned() bool {
	return rd.rule.CreatedBy == serviceConformancePacks
}

// upsertRule stores rule, keeping the identity and results of an existing one.
// The caller holds createMu and has validated the rule.
func (m *Mock) upsertRule(rule *driver.ConfigRule) {
	next := copyRule(rule)
	next.ConfigRuleState = driver.RuleStateActive

	if existing, ok := m.rules.Get(rule.ConfigRuleName); ok {
		_ = m.editRule(existing, func(cur *ruleData) error {
			next.ConfigRuleArn = cur.rule.ConfigRuleArn
			next.ConfigRuleID = cur.rule.ConfigRuleID
			next.CreatedBy = cur.rule.CreatedBy
			next.Compliance = cur.rule.Compliance
			next.LastSuccessfulEval = cur.rule.LastSuccessfulEval

			// Results of a different check say nothing about the new one.
			if sourceIdentifier(&cur.rule) != sourceIdentifier(&next) {
				cur.evals = nil
				next.Compliance = driver.ComplianceInsufficientData
				next.LastSuccessfulEval = time.Time{}
			}

			cur.rule = next

			return nil
		})

		return
	}

	next.ConfigRuleID = idgen.GenerateID("config-rule-")
	next.ConfigRuleArn = m.arn("config-rule/" + next.ConfigRuleID)
	next.Compliance = driver.ComplianceInsufficientData
	next.LastSuccessfulEval = time.Time{}

	m.rules.Set(next.ConfigRuleName, &ruleData{rule: next, resultToken: m.issueResultToken(next.ConfigRuleName)})
}

func sourceIdentifier(r *driver.ConfigRule) string {
	if r.Source == nil {
		return ""
	}

	return r.Source.Owner + "/" + r.Source.SourceIdentifier
}

func validateRule(rule *driver.ConfigRule) error {
	if rule.ConfigRuleName == "" {
		return invalidParameter("ConfigRuleName is required")
	}

	if err := validateRuleSource(rule.Source); err != nil {
		return err
	}

	if err := validateMaxExecutionFrequency(rule.MaximumExecutionFrequency); err != nil {
		return err
	}

	return validateInputParameters(rule)
}

// validateRuleSource validates a rule's Source: Owner must be one of the known
// values, and a managed rule requires a SourceIdentifier.
func validateRuleSource(src *driver.RuleSource) error {
	if src == nil || src.Owner == "" {
		return invalidParameter("Source.Owner is required")
	}

	switch src.Owner {
	case ownerAWS:
		if src.SourceIdentifier == "" {
			return invalidParameter("Source.SourceIdentifier is required for AWS-managed rules")
		}
	case "CUSTOM_LAMBDA":
		if src.SourceIdentifier == "" {
			return invalidParameter("Source.SourceIdentifier is required for CUSTOM_LAMBDA rules")
		}
	case "CUSTOM_POLICY":
		// Custom-policy rules carry PolicyText rather than a SourceIdentifier.
	default:
		return invalidParameter("Source.Owner %q is invalid (want AWS, CUSTOM_LAMBDA or CUSTOM_POLICY)", src.Owner)
	}

	return nil
}

// validateMaxExecutionFrequency validates a MaximumExecutionFrequency value if
// present; an empty value is allowed (event-triggered rules).
func validateMaxExecutionFrequency(freq string) error {
	if freq == "" {
		return nil
	}

	switch freq {
	case "One_Hour", "Three_Hours", "Six_Hours", "Twelve_Hours", "TwentyFour_Hours":
		return nil
	default:
		return invalidParameter("MaximumExecutionFrequency %q is invalid", freq)
	}
}

func copyRule(r *driver.ConfigRule) driver.ConfigRule {
	out := *r
	out.Tags = copyTags(r.Tags)

	if r.Scope != nil {
		s := *r.Scope
		s.ComplianceResourceTypes = copyStrings(r.Scope.ComplianceResourceTypes)
		out.Scope = &s
	}

	if r.Source != nil {
		src := *r.Source
		out.Source = &src
	}

	return out
}

func (m *Mock) allRules() []driver.ConfigRule {
	keys := sortedKeys(m.rules.Keys())
	out := make([]driver.ConfigRule, 0, len(keys))

	for _, k := range keys {
		rd, ok := m.rules.Get(k)
		if !ok {
			continue
		}

		out = append(out, copyRule(&rd.rule))
	}

	return out
}

// namedRules returns the named rules (all if empty). A named-but-absent rule is
// a NoSuchConfigRuleException.
func (m *Mock) namedRules(names []string) ([]driver.ConfigRule, error) {
	for _, n := range names {
		if !m.rules.Has(n) {
			return nil, noSuchConfigRule(n)
		}
	}

	return filterByNames(m.allRules(), func(r driver.ConfigRule) string { return r.ConfigRuleName }, names), nil
}

// DescribeConfigRules returns the named rules (all if empty), paginated. A
// named-but-absent rule is a NoSuchConfigRuleException. It must not record
// resources: the inventory the recorder reads lists config rules through it.
func (m *Mock) DescribeConfigRules(
	_ context.Context, names []string, page driver.Page,
) ([]driver.ConfigRule, string, error) {
	rules, err := m.namedRules(names)
	if err != nil {
		return nil, "", err
	}

	return paginate(rules, page)
}

// DeleteConfigRule removes a rule and any attached remediation configuration. A
// rule that belongs to a conformance pack is removed with the pack.
func (m *Mock) DeleteConfigRule(_ context.Context, name string) error {
	m.createMu.Lock()
	defer m.createMu.Unlock()

	rd, ok := m.rules.Get(name)
	if !ok {
		return noSuchConfigRule(name)
	}

	if rd.packOwned() {
		return packOwned(name)
	}

	m.removeRule(name)

	return nil
}

// removeRule deletes a rule with everything attached to it. The caller holds
// createMu.
func (m *Mock) removeRule(name string) {
	m.rules.Delete(name)

	// Release the dependent remediation config and exceptions so they aren't
	// orphaned.
	m.remediation.Delete(name)
	m.authMu.Lock()
	delete(m.remExceptions, name)
	m.authMu.Unlock()

	// Drop any result tokens issued for the deleted rule so stale tokens can't be
	// replayed against a recreated same-named rule.
	m.tokenMu.Lock()
	for token, rn := range m.evalTokens {
		if rn == name {
			delete(m.evalTokens, token)
		}
	}
	m.tokenMu.Unlock()
}

// DescribeConfigRuleEvaluationStatus returns per-rule evaluation status (all if
// empty), paginated.
func (m *Mock) DescribeConfigRuleEvaluationStatus(
	_ context.Context, names []string, page driver.Page,
) ([]driver.ConfigRule, string, error) {
	rules, err := m.namedRules(names)
	if err != nil {
		return nil, "", err
	}

	return paginate(rules, page)
}

// StartConfigRulesEvaluation evaluates the named rules against the recorded
// resources. Every named rule also gets a fresh opaque result token, the way
// real Config hands one to a rule's evaluator; results of a rule that is not
// evaluated here arrive through PutEvaluations carrying that token.
func (m *Mock) StartConfigRulesEvaluation(ctx context.Context, names []string) error {
	for _, n := range names {
		if !m.rules.Has(n) {
			return noSuchConfigRule(n)
		}
	}

	for _, n := range names {
		rd, ok := m.rules.Get(n)
		if !ok {
			continue
		}

		token := m.issueResultToken(n)

		_ = m.editRule(rd, func(cur *ruleData) error {
			cur.resultToken = token

			return nil
		})
	}

	if len(names) == 0 {
		return nil
	}

	m.syncResources(ctx)
	m.evaluateRules(ctx, names, true)

	return nil
}

// GetCustomRulePolicy returns the Guard policy text of a custom-policy rule.
func (m *Mock) GetCustomRulePolicy(_ context.Context, ruleName string) (string, error) {
	rd, ok := m.rules.Get(ruleName)
	if !ok {
		return "", noSuchConfigRule(ruleName)
	}

	if rd.rule.Source != nil {
		return rd.rule.Source.PolicyText, nil
	}

	return "", nil
}

// The AWS-managed rules evaluated here are the ones whose documented check can
// be decided from what the emulator really stores about a resource. Any other
// identifier is accepted by PutConfigRule and stays INSUFFICIENT_DATA: a made-up
// COMPLIANT would hide a real problem.

// Resource types the managed rules evaluate.
const (
	typeInstance      = "AWS::EC2::Instance"
	typeVolume        = "AWS::EC2::Volume"
	typeSecurityGroup = "AWS::EC2::SecurityGroup"
	typeEIP           = "AWS::EC2::EIP"
	typeBucket        = "AWS::S3::Bucket"
	typeDBInstance    = "AWS::RDS::DBInstance"
	typeTable         = "AWS::DynamoDB::Table"
	typeKMSKey        = "AWS::KMS::Key"
	typeTopic         = "AWS::SNS::Topic"
	typeFunction      = "AWS::Lambda::Function"
)

// Kinds of managed-rule parameter values.
const (
	paramString = "String"
	paramInt    = "int"
	paramBool   = "boolean"
	paramCSV    = "CSV"
)

// processCheck is the managed rule whose results come from outside of Config.
const processCheck = "AWS_CONFIG_PROCESS_CHECK"

const anyIPv4, anyIPv6 = "0.0.0.0/0", "::/0"

const (
	ownerAWS     = "AWS"
	protocolAll  = "-1"
	protocolTCP  = "tcp"
	sshPort      = 22
	stateEnabled = "Enabled"
	engineAurora = "aurora"
	paramKeyIDs  = "kmsKeyIds"

	keyPendingDeletion = "PendingDeletion"
)

// ruleParam declares one input parameter of a managed rule.
type ruleParam struct {
	kind     string
	required bool
}

// managedRule is one AWS-managed rule: the types it evaluates, the input
// parameters it accepts, and its check.
type managedRule struct {
	types  []string
	params map[string]ruleParam
	check  func(in *ruleInput) verdict
}

// verdict is the outcome of checking one resource. The zero verdict means the
// item does not hold what the check needs, so nothing is reported.
type verdict struct {
	compliance string
	annotation string
}

// ruleInput is what a check reads.
type ruleInput struct {
	item   *driver.ConfigurationItem
	params map[string]string
}

func compliantIf(ok bool, annotation string) verdict {
	if ok {
		return verdict{compliance: driver.ComplianceCompliant}
	}

	return verdict{compliance: driver.ComplianceNonCompliant, annotation: annotation}
}

func notApplicable() verdict { return verdict{compliance: driver.ComplianceNotApplicable} }

func optional(kind string) ruleParam { return ruleParam{kind: kind} }

// csv returns a parameter as a list. Empty entries are dropped.
func (in *ruleInput) csv(name string) []string {
	var out []string

	for _, v := range strings.Split(in.params[name], ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}

	return out
}

// decode reads the item's configuration document into v.
func (in *ruleInput) decode(v any) bool {
	return in.item.Configuration != "" && json.Unmarshal([]byte(in.item.Configuration), v) == nil
}

// decodeExtra reads one supplementary configuration document into v. A document
// the recorder stored as null leaves v unchanged: the feature is not configured.
func (in *ruleInput) decodeExtra(name string, v any) bool {
	doc, ok := in.item.SupplementaryConfig[name]

	return ok && json.Unmarshal([]byte(doc), v) == nil
}

// managedRules returns the managed rules that are evaluated, by identifier.
func managedRules() map[string]managedRule {
	rules := map[string]managedRule{
		"REQUIRED_TAGS": {types: requiredTagsTypes(), params: requiredTagsParams(), check: checkRequiredTags},
		"DYNAMODB_PITR_ENABLED": {
			types: []string{typeTable}, check: checkTablePITR,
		},
		"CMK_BACKING_KEY_ROTATION_ENABLED": {
			types: []string{typeKMSKey}, check: checkKeyRotation,
		},
		"KMS_CMK_NOT_SCHEDULED_FOR_DELETION": {
			types: []string{typeKMSKey}, params: map[string]ruleParam{paramKeyIDs: optional(paramCSV)}, check: checkKeyDeletion,
		},
		"SNS_ENCRYPTED_KMS": {
			types: []string{typeTopic}, params: map[string]ruleParam{paramKeyIDs: optional(paramCSV)}, check: checkTopicEncrypted,
		},
		"LAMBDA_INSIDE_VPC": {
			types: []string{typeFunction}, params: map[string]ruleParam{"subnetIds": optional(paramCSV)}, check: checkFunctionVPC,
		},
		"LAMBDA_DLQ_CHECK": {
			types: []string{typeFunction}, params: map[string]ruleParam{"dlqArns": optional(paramCSV)}, check: checkFunctionDLQ,
		},
	}

	for _, group := range []map[string]managedRule{ec2Rules(), s3Rules(), rdsRules()} {
		for id, r := range group {
			rules[id] = r
		}
	}

	return rules
}

func ec2Rules() map[string]managedRule {
	ports := map[string]ruleParam{"blockedPorts": optional(paramCSV)}
	for i := range defaultBlockedPorts() {
		ports["blockedPort"+strconv.Itoa(i+1)] = optional(paramInt)
	}

	return map[string]managedRule{
		"INCOMING_SSH_DISABLED":             {types: []string{typeSecurityGroup}, check: checkIncomingSSH},
		"RESTRICTED_INCOMING_TRAFFIC":       {types: []string{typeSecurityGroup}, params: ports, check: checkIncomingPorts},
		"VPC_DEFAULT_SECURITY_GROUP_CLOSED": {types: []string{typeSecurityGroup}, check: checkDefaultGroupClosed},
		"ENCRYPTED_VOLUMES": {
			types: []string{typeVolume}, params: map[string]ruleParam{"kmsId": optional(paramString)}, check: checkVolumeEncrypted,
		},
		"EC2_VOLUME_INUSE_CHECK": {
			types: []string{typeVolume}, params: map[string]ruleParam{"deleteOnTermination": optional(paramBool)}, check: checkVolumeInUse,
		},
		"EIP_ATTACHED":              {types: []string{typeEIP}, check: checkAddressAttached},
		"EC2_IMDSV2_CHECK":          {types: []string{typeInstance}, check: checkIMDSv2},
		"EC2_INSTANCE_NO_PUBLIC_IP": {types: []string{typeInstance}, check: checkNoPublicIP},
		"DESIRED_INSTANCE_TYPE": {
			types:  []string{typeInstance},
			params: map[string]ruleParam{"instanceType": {kind: paramCSV, required: true}},
			check:  checkInstanceType,
		},
		"INSTANCES_IN_VPC": {
			types: []string{typeInstance}, params: map[string]ruleParam{"vpcId": optional(paramString)}, check: checkInstanceVPC,
		},
	}
}

func s3Rules() map[string]managedRule {
	return map[string]managedRule{
		"S3_BUCKET_VERSIONING_ENABLED": {
			types:  []string{typeBucket},
			params: map[string]ruleParam{"isMfaDeleteEnabled": optional(paramString)},
			check:  checkBucketVersioning,
		},
		"S3_BUCKET_SERVER_SIDE_ENCRYPTION_ENABLED": {types: []string{typeBucket}, check: checkBucketEncryption},
		"S3_BUCKET_LEVEL_PUBLIC_ACCESS_PROHIBITED": {
			types:  []string{typeBucket},
			params: map[string]ruleParam{"excludedPublicBuckets": optional(paramCSV)},
			check:  checkBucketPublicAccess,
		},
		"S3_BUCKET_LOGGING_ENABLED": {
			types:  []string{typeBucket},
			params: map[string]ruleParam{"targetBucket": optional(paramString), "targetPrefix": optional(paramString)},
			check:  checkBucketLogging,
		},
	}
}

func rdsRules() map[string]managedRule {
	return map[string]managedRule{
		"RDS_STORAGE_ENCRYPTED": {
			types: []string{typeDBInstance}, params: map[string]ruleParam{"kmsKeyId": optional(paramString)}, check: checkDBEncrypted,
		},
		"RDS_INSTANCE_PUBLIC_ACCESS_CHECK": {types: []string{typeDBInstance}, check: checkDBNotPublic},
		"RDS_MULTI_AZ_SUPPORT":             {types: []string{typeDBInstance}, check: checkDBMultiAZ},
		"DB_INSTANCE_BACKUP_ENABLED": {
			types: []string{typeDBInstance},
			params: map[string]ruleParam{
				"backupRetentionMinimum": optional(paramInt), "backupRetentionPeriod": optional(paramInt),
				"checkReadReplicas": optional(paramBool), "preferredBackupWindow": optional(paramString),
			},
			check: checkDBBackup,
		},
		"RDS_INSTANCE_DELETION_PROTECTION_ENABLED": {
			types:  []string{typeDBInstance},
			params: map[string]ruleParam{"databaseEngines": optional(paramCSV)},
			check:  checkDBDeletionProtection,
		},
	}
}

// managedRuleFor returns the evaluated managed rule behind a config rule, or
// false when it is a custom rule or one that is not evaluated here.
func managedRuleFor(rule *driver.ConfigRule) (managedRule, bool) {
	if rule.Source == nil || rule.Source.Owner != ownerAWS {
		return managedRule{}, false
	}

	r, ok := managedRules()[rule.Source.SourceIdentifier]

	return r, ok
}

// ruleParameters decodes a rule's InputParameters. Config passes parameter
// values as strings; plain JSON numbers and booleans are accepted too.
func ruleParameters(doc string) (map[string]string, error) {
	raw, err := rawParameters(doc)
	if err != nil {
		return nil, err
	}

	out := make(map[string]string, len(raw))

	for k, v := range raw {
		var s string
		if json.Unmarshal(v, &s) != nil {
			s = string(v)
		}

		out[k] = s
	}

	return out, nil
}

func rawParameters(doc string) (map[string]json.RawMessage, error) {
	raw := map[string]json.RawMessage{}
	if strings.TrimSpace(doc) == "" {
		return raw, nil
	}

	if err := json.Unmarshal([]byte(doc), &raw); err != nil {
		return nil, invalidParameter("InputParameters must be a JSON object")
	}

	return raw, nil
}

// scalarParameters rejects an object, a list or a null as a parameter value.
func scalarParameters(doc string) error {
	raw, err := rawParameters(doc)
	if err != nil {
		return err
	}

	for name, v := range raw {
		if strings.ContainsRune("{[n", rune(v[0])) {
			return invalidParameter("the InputParameters value of %q must be a string, a number or a boolean", name)
		}
	}

	return nil
}

// validateInputParameters rejects malformed InputParameters and, for the
// managed rules evaluated here, unknown, missing or mistyped parameters.
func validateInputParameters(rule *driver.ConfigRule) error {
	params, err := ruleParameters(rule.InputParameters)
	if err != nil {
		return err
	}

	mr, ok := managedRuleFor(rule)
	if !ok {
		return nil
	}

	if err := scalarParameters(rule.InputParameters); err != nil {
		return err
	}

	for name, value := range params {
		p, known := mr.params[name]
		if !known {
			return invalidParameter("unknown parameter %q in InputParameters for rule %s", name, rule.Source.SourceIdentifier)
		}

		if !validParam(p.kind, value) {
			return invalidParameter("InputParameters value %q for %q is not a valid %s", value, name, p.kind)
		}
	}

	for name, p := range mr.params {
		if p.required && strings.TrimSpace(params[name]) == "" {
			return invalidParameter("required parameter %q is missing from InputParameters", name)
		}
	}

	return nil
}

func validParam(kind, value string) bool {
	switch kind {
	case paramInt:
		_, err := strconv.Atoi(strings.TrimSpace(value))

		return err == nil
	case paramBool:
		return strings.EqualFold(value, "true") || strings.EqualFold(value, "false")
	default:
		return true
	}
}

func isTrue(value string) bool { return strings.EqualFold(strings.TrimSpace(value), "true") }

// inScope reports whether a rule's scope covers an item.
func inScope(s *driver.RuleScope, i *driver.ConfigurationItem) bool {
	if s == nil {
		return true
	}

	if len(s.ComplianceResourceTypes) > 0 && !containsString(s.ComplianceResourceTypes, i.ResourceType) {
		return false
	}

	if s.ComplianceResourceID != "" && s.ComplianceResourceID != i.ResourceID {
		return false
	}

	if s.TagKey == "" {
		return true
	}

	v, ok := i.Tags[s.TagKey]

	return ok && (s.TagValue == "" || s.TagValue == v)
}

// --- EC2 ---

type instanceConfig struct {
	InstanceType    string `json:"instanceType"`
	PublicIP        string `json:"publicIpAddress"`
	VpcID           string `json:"vpcId"`
	MetadataOptions *struct {
		HTTPTokens string `json:"httpTokens"`
	} `json:"metadataOptions"`
}

func checkIMDSv2(in *ruleInput) verdict {
	var cfg instanceConfig
	if !in.decode(&cfg) {
		return verdict{}
	}

	if cfg.MetadataOptions == nil {
		return verdict{}
	}

	return compliantIf(cfg.MetadataOptions.HTTPTokens == "required", "The instance does not require IMDSv2.")
}

func checkNoPublicIP(in *ruleInput) verdict {
	var cfg instanceConfig
	if !in.decode(&cfg) {
		return verdict{}
	}

	return compliantIf(cfg.PublicIP == "", "The instance has a public IP address.")
}

func checkInstanceType(in *ruleInput) verdict {
	var cfg instanceConfig
	if !in.decode(&cfg) {
		return verdict{}
	}

	return compliantIf(slices.Contains(in.csv("instanceType"), cfg.InstanceType),
		"The instance type "+cfg.InstanceType+" is not in the list of desired types.")
}

func checkInstanceVPC(in *ruleInput) verdict {
	var cfg instanceConfig
	if !in.decode(&cfg) {
		return verdict{}
	}

	if want := in.params["vpcId"]; want != "" {
		return compliantIf(cfg.VpcID == want, "The instance is not in VPC "+want+".")
	}

	return compliantIf(cfg.VpcID != "", "The instance is not in a VPC.")
}

type volumeConfig struct {
	Encrypted   bool   `json:"encrypted"`
	KmsKeyID    string `json:"kmsKeyId"`
	Attachments []struct {
		DeleteOnTermination bool `json:"deleteOnTermination"`
	} `json:"attachments"`
}

func checkVolumeEncrypted(in *ruleInput) verdict {
	var cfg volumeConfig
	if !in.decode(&cfg) {
		return verdict{}
	}

	if len(cfg.Attachments) == 0 {
		return notApplicable()
	}

	if !cfg.Encrypted {
		return compliantIf(false, "The attached volume is not encrypted.")
	}

	want := in.params["kmsId"]

	return compliantIf(want == "" || sameKey(want, cfg.KmsKeyID), "The volume is not encrypted with the KMS key "+want+".")
}

func checkVolumeInUse(in *ruleInput) verdict {
	var cfg volumeConfig
	if !in.decode(&cfg) {
		return verdict{}
	}

	if len(cfg.Attachments) == 0 {
		return compliantIf(false, "The volume is not attached to an instance.")
	}

	return compliantIf(!isTrue(in.params["deleteOnTermination"]) || cfg.Attachments[0].DeleteOnTermination,
		"The volume is not deleted when its instance is terminated.")
}

// sameKey compares KMS key references: an id matches the ARN that ends in it.
func sameKey(a, b string) bool {
	return a != "" && lastSegment(a) == lastSegment(b)
}

func lastSegment(ref string) string {
	return ref[strings.LastIndexByte(ref, '/')+1:]
}

func checkAddressAttached(in *ruleInput) verdict {
	var cfg struct {
		InstanceID         string `json:"instanceId"`
		NetworkInterfaceID string `json:"networkInterfaceId"`
	}

	if !in.decode(&cfg) {
		return verdict{}
	}

	return compliantIf(cfg.InstanceID != "" || cfg.NetworkInterfaceID != "",
		"The Elastic IP address is not attached to an instance or a network interface.")
}

type ipPermission struct {
	IPProtocol string `json:"ipProtocol"`
	FromPort   *int   `json:"fromPort"`
	ToPort     *int   `json:"toPort"`
	IPv4Ranges []struct {
		CidrIP string `json:"cidrIp"`
	} `json:"ipv4Ranges"`
	IPv6Ranges []struct {
		CidrIPv6 string `json:"cidrIpv6"`
	} `json:"ipv6Ranges"`
}

type securityGroupConfig struct {
	GroupName string         `json:"groupName"`
	Ingress   []ipPermission `json:"ipPermissions"`
	Egress    []ipPermission `json:"ipPermissionsEgress"`
}

// openToWorld reports whether the permission allows any IPv4 or IPv6 address.
func (p *ipPermission) openToWorld() bool {
	for _, r := range p.IPv4Ranges {
		if r.CidrIP == anyIPv4 {
			return true
		}
	}

	for _, r := range p.IPv6Ranges {
		if r.CidrIPv6 == anyIPv6 {
			return true
		}
	}

	return false
}

// coversTCP reports whether the permission allows TCP traffic to port.
func (p *ipPermission) coversTCP(port int) bool {
	if p.IPProtocol == protocolAll {
		return true
	}

	// 6 is the protocol number of TCP; a rule may be written with either.
	if p.IPProtocol != protocolTCP && p.IPProtocol != "6" {
		return false
	}

	return p.FromPort == nil || p.ToPort == nil || (*p.FromPort <= port && port <= *p.ToPort)
}

// openPort returns the first of ports that a group opens to the world.
func (c *securityGroupConfig) openPort(ports []int) (int, bool) {
	for i := range c.Ingress {
		if !c.Ingress[i].openToWorld() {
			continue
		}

		for _, port := range ports {
			if c.Ingress[i].coversTCP(port) {
				return port, true
			}
		}
	}

	return 0, false
}

func checkOpenPorts(in *ruleInput, ports []int) verdict {
	var cfg securityGroupConfig
	if !in.decode(&cfg) {
		return verdict{}
	}

	port, open := cfg.openPort(ports)

	return compliantIf(!open, fmt.Sprintf("The security group allows unrestricted incoming TCP traffic to port %d.", port))
}

func checkIncomingSSH(in *ruleInput) verdict {
	return checkOpenPorts(in, []int{sshPort})
}

// defaultBlockedPorts are the documented defaults of blockedPort1 to 5.
func defaultBlockedPorts() []int {
	return []int{20, 21, 3389, 3306, 4333}
}

func checkIncomingPorts(in *ruleInput) verdict {
	ports := defaultBlockedPorts()

	for i := range ports {
		if v, err := strconv.Atoi(strings.TrimSpace(in.params["blockedPort"+strconv.Itoa(i+1)])); err == nil {
			ports[i] = v
		}
	}

	for _, p := range in.csv("blockedPorts") {
		if v, err := strconv.Atoi(p); err == nil {
			ports = append(ports, v)
		}
	}

	return checkOpenPorts(in, ports)
}

func checkDefaultGroupClosed(in *ruleInput) verdict {
	var cfg securityGroupConfig
	if !in.decode(&cfg) {
		return verdict{}
	}

	if cfg.GroupName != "default" {
		return notApplicable()
	}

	return compliantIf(len(cfg.Ingress)+len(cfg.Egress) == 0, "The default security group has inbound or outbound rules.")
}

// --- S3 ---

func checkBucketVersioning(in *ruleInput) verdict {
	var cfg struct {
		Status      string `json:"status"`
		IsMfaDelete bool   `json:"isMfaDeleteEnabled"`
	}

	if !in.decodeExtra("BucketVersioningConfiguration", &cfg) {
		return verdict{}
	}

	if cfg.Status != stateEnabled {
		return compliantIf(false, "Versioning is not enabled for the bucket.")
	}

	return compliantIf(!isTrue(in.params["isMfaDeleteEnabled"]) || cfg.IsMfaDelete, "MFA delete is not enabled for the bucket.")
}

func checkBucketEncryption(in *ruleInput) verdict {
	var cfg struct {
		Rules []json.RawMessage `json:"rules"`
	}

	if !in.decodeExtra("ServerSideEncryptionConfiguration", &cfg) {
		return verdict{}
	}

	return compliantIf(len(cfg.Rules) > 0, "Default encryption is not enabled for the bucket.")
}

func checkBucketPublicAccess(in *ruleInput) verdict {
	if slices.Contains(in.csv("excludedPublicBuckets"), in.item.ResourceID) {
		return compliantIf(true, "")
	}

	var cfg struct {
		BlockPublicAcls       bool `json:"blockPublicAcls"`
		IgnorePublicAcls      bool `json:"ignorePublicAcls"`
		BlockPublicPolicy     bool `json:"blockPublicPolicy"`
		RestrictPublicBuckets bool `json:"restrictPublicBuckets"`
	}

	if !in.decodeExtra("PublicAccessBlockConfiguration", &cfg) {
		return verdict{}
	}

	return compliantIf(cfg.BlockPublicAcls && cfg.IgnorePublicAcls && cfg.BlockPublicPolicy && cfg.RestrictPublicBuckets,
		"The bucket does not block all public access.")
}

func checkBucketLogging(in *ruleInput) verdict {
	var cfg struct {
		Bucket string `json:"destinationBucketName"`
		Prefix string `json:"logFilePrefix"`
	}

	if !in.decodeExtra("BucketLoggingConfiguration", &cfg) {
		return verdict{}
	}

	if cfg.Bucket == "" {
		return compliantIf(false, "Logging is not enabled for the bucket.")
	}

	bucket, prefix := in.params["targetBucket"], in.params["targetPrefix"]

	return compliantIf((bucket == "" || bucket == cfg.Bucket) && (prefix == "" || prefix == cfg.Prefix),
		"The bucket does not log to the required target.")
}

// --- RDS ---

type dbInstanceConfig struct {
	Engine                string `json:"engine"`
	StorageEncrypted      bool   `json:"storageEncrypted"`
	KmsKeyID              string `json:"kmsKeyId"`
	PubliclyAccessible    bool   `json:"publiclyAccessible"`
	MultiAZ               bool   `json:"multiAZ"`
	BackupRetentionPeriod int    `json:"backupRetentionPeriod"`
	PreferredBackupWindow string `json:"preferredBackupWindow"`
	DeletionProtection    bool   `json:"deletionProtection"`
	ClusterID             string `json:"dBClusterIdentifier"`
	ReplicaSource         string `json:"readReplicaSourceDBInstanceIdentifier"`
}

// clustered reports whether the instance belongs to an Aurora, DocumentDB or
// Neptune cluster, whose durability settings live on the cluster.
func (c *dbInstanceConfig) clustered() bool {
	return c.ClusterID != "" || strings.HasPrefix(c.Engine, engineAurora) || c.Engine == "docdb" || c.Engine == "neptune"
}

func checkDBEncrypted(in *ruleInput) verdict {
	var cfg dbInstanceConfig
	if !in.decode(&cfg) {
		return verdict{}
	}

	if !cfg.StorageEncrypted {
		return compliantIf(false, "Storage encryption is not enabled for the DB instance.")
	}

	want := in.params["kmsKeyId"]

	return compliantIf(want == "" || sameKey(want, cfg.KmsKeyID), "The DB instance is not encrypted with the KMS key "+want+".")
}

func checkDBNotPublic(in *ruleInput) verdict {
	var cfg dbInstanceConfig
	if !in.decode(&cfg) {
		return verdict{}
	}

	return compliantIf(!cfg.PubliclyAccessible, "The DB instance is publicly accessible.")
}

func checkDBMultiAZ(in *ruleInput) verdict {
	var cfg dbInstanceConfig
	if !in.decode(&cfg) {
		return verdict{}
	}

	if cfg.clustered() {
		return notApplicable()
	}

	return compliantIf(cfg.MultiAZ, "Multi-AZ is not enabled for the DB instance.")
}

func checkDBBackup(in *ruleInput) verdict {
	var cfg dbInstanceConfig
	if !in.decode(&cfg) {
		return verdict{}
	}

	if cfg.ReplicaSource != "" && !isTrue(in.params["checkReadReplicas"]) {
		return notApplicable()
	}

	if cfg.BackupRetentionPeriod == 0 {
		return compliantIf(false, "Automated backups are not enabled for the DB instance.")
	}

	if v, err := strconv.Atoi(strings.TrimSpace(in.params["backupRetentionMinimum"])); err == nil && cfg.BackupRetentionPeriod < v {
		return compliantIf(false, fmt.Sprintf("The backup retention period is shorter than %d days.", v))
	}

	if v, err := strconv.Atoi(strings.TrimSpace(in.params["backupRetentionPeriod"])); err == nil && cfg.BackupRetentionPeriod != v {
		return compliantIf(false, fmt.Sprintf("The backup retention period is not %d days.", v))
	}

	window := in.params["preferredBackupWindow"]

	return compliantIf(window == "" || window == cfg.PreferredBackupWindow, "The preferred backup window is not "+window+".")
}

func checkDBDeletionProtection(in *ruleInput) verdict {
	var cfg dbInstanceConfig
	if !in.decode(&cfg) {
		return verdict{}
	}

	engines := in.csv("databaseEngines")
	if cfg.clustered() || (len(engines) > 0 && !slices.Contains(engines, cfg.Engine)) {
		return notApplicable()
	}

	return compliantIf(cfg.DeletionProtection, "Deletion protection is not enabled for the DB instance.")
}

// --- Other services ---

func checkTablePITR(in *ruleInput) verdict {
	var cfg struct {
		PITR struct {
			Status string `json:"pointInTimeRecoveryStatus"`
		} `json:"pointInTimeRecoveryDescription"`
	}

	if !in.decodeExtra("ContinuousBackupsDescription", &cfg) {
		return verdict{}
	}

	return compliantIf(cfg.PITR.Status == "ENABLED", "Point-in-time recovery is not enabled for the table.")
}

type keyConfig struct {
	KeyState       string `json:"keyState"`
	KeySpec        string `json:"keySpec"`
	Origin         string `json:"origin"`
	KeyManager     string `json:"keyManager"`
	CustomKeyStore string `json:"customKeyStoreId"`
}

func (in *ruleInput) customerKey() (cfg keyConfig, skip *verdict) {
	if !in.decode(&cfg) {
		return cfg, &verdict{}
	}

	if cfg.KeyManager == ownerAWS {
		na := notApplicable()

		return cfg, &na
	}

	return cfg, nil
}

// checkKeyRotation covers the keys automatic rotation supports: symmetric
// encryption keys with KMS key material outside a custom key store.
func checkKeyRotation(in *ruleInput) verdict {
	cfg, skip := in.customerKey()
	if skip != nil {
		return *skip
	}

	if cfg.KeySpec != "SYMMETRIC_DEFAULT" || cfg.Origin != "AWS_KMS" || cfg.CustomKeyStore != "" || cfg.KeyState == keyPendingDeletion {
		return notApplicable()
	}

	var rotation struct {
		Enabled bool `json:"keyRotationEnabled"`
	}

	if !in.decodeExtra("KeyRotationStatus", &rotation) {
		return verdict{}
	}

	return compliantIf(rotation.Enabled, "Automatic rotation is not enabled for the key.")
}

func checkKeyDeletion(in *ruleInput) verdict {
	cfg, skip := in.customerKey()
	if skip != nil {
		return *skip
	}

	if ids := in.csv(paramKeyIDs); len(ids) > 0 &&
		!slices.ContainsFunc(ids, func(id string) bool { return sameKey(id, in.item.ResourceID) }) {
		return notApplicable()
	}

	return compliantIf(cfg.KeyState != keyPendingDeletion, "The key is scheduled for deletion.")
}

func checkTopicEncrypted(in *ruleInput) verdict {
	var cfg struct {
		KmsMasterKeyID string `json:"KmsMasterKeyId"`
	}

	if !in.decode(&cfg) {
		return verdict{}
	}

	if cfg.KmsMasterKeyID == "" {
		return compliantIf(false, "The topic is not encrypted with AWS KMS.")
	}

	ids := in.csv(paramKeyIDs)

	return compliantIf(len(ids) == 0 ||
		slices.ContainsFunc(ids, func(id string) bool { return sameKey(id, cfg.KmsMasterKeyID) }),
		"The topic is not encrypted with one of the required KMS keys.")
}

func checkFunctionVPC(in *ruleInput) verdict {
	var cfg struct {
		VpcConfig struct {
			SubnetIDs []string `json:"subnetIds"`
		} `json:"vpcConfig"`
	}

	if !in.decode(&cfg) {
		return verdict{}
	}

	subnets := cfg.VpcConfig.SubnetIDs
	if len(subnets) == 0 {
		return compliantIf(false, "The function is not in a VPC.")
	}

	if allowed := in.csv("subnetIds"); len(allowed) > 0 {
		for _, s := range subnets {
			if !slices.Contains(allowed, s) {
				return compliantIf(false, "The function uses the subnet "+s+", which is not in the list.")
			}
		}
	}

	return compliantIf(true, "")
}

func checkFunctionDLQ(in *ruleInput) verdict {
	var cfg struct {
		DeadLetterConfig struct {
			TargetArn string `json:"targetArn"`
		} `json:"deadLetterConfig"`
	}

	if !in.decode(&cfg) {
		return verdict{}
	}

	target := cfg.DeadLetterConfig.TargetArn
	if target == "" {
		return compliantIf(false, "The function has no dead-letter queue.")
	}

	arns := in.csv("dlqArns")

	return compliantIf(len(arns) == 0 || slices.Contains(arns, target), "The dead-letter queue "+target+" is not in the list.")
}

// requiredTagsTypes are the types REQUIRED_TAGS evaluates that the emulator
// records.
func requiredTagsTypes() []string {
	return []string{
		"AWS::ACM::Certificate", typeTable, typeInstance, "AWS::EC2::InternetGateway",
		"AWS::EC2::NetworkInterface", "AWS::EC2::RouteTable", typeSecurityGroup, "AWS::EC2::Subnet", typeVolume,
		"AWS::EC2::VPC", "AWS::ElasticLoadBalancingV2::LoadBalancer", typeDBInstance, "AWS::RDS::DBSnapshot",
		"AWS::Redshift::Cluster", typeBucket,
	}
}

// maxRequiredTags is how many tags REQUIRED_TAGS checks at a time.
const maxRequiredTags = 6

func requiredTagsParams() map[string]ruleParam {
	out := map[string]ruleParam{}

	for i := 1; i <= maxRequiredTags; i++ {
		n := strconv.Itoa(i)
		out["tag"+n+"Key"] = optional(paramString)
		out["tag"+n+"Value"] = optional(paramCSV)
	}

	return out
}

func checkRequiredTags(in *ruleInput) verdict {
	for i := 1; i <= maxRequiredTags; i++ {
		n := strconv.Itoa(i)

		key := in.params["tag"+n+"Key"]
		if key == "" {
			// CostCenter is the documented default of tag1Key, the one required key.
			if i > 1 {
				continue
			}

			key = "CostCenter"
		}

		value, ok := in.item.Tags[key]
		if !ok {
			return compliantIf(false, "The resource does not have the required tag "+key+".")
		}

		if allowed := in.csv("tag" + n + "Value"); len(allowed) > 0 && !slices.Contains(allowed, value) {
			return compliantIf(false, "The tag "+key+" does not have one of the required values.")
		}
	}

	return compliantIf(true, "")
}
