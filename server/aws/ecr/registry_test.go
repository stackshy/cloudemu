package ecr_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsecr "github.com/aws/aws-sdk-go-v2/service/ecr"
	ecrtypes "github.com/aws/aws-sdk-go-v2/service/ecr/types"
)

// TestSDKECRRegistryPolicy round-trips the registry-level permissions policy and
// asserts the NotFound guard: a GET/DELETE with no policy set surfaces
// RegistryPolicyNotFoundException.
func TestSDKECRRegistryPolicy(t *testing.T) {
	client := newECRClient(t)
	ctx := context.Background()

	if _, err := client.GetRegistryPolicy(ctx, &awsecr.GetRegistryPolicyInput{}); err == nil {
		t.Fatal("GetRegistryPolicy with none set: expected error")
	} else {
		var nf *ecrtypes.RegistryPolicyNotFoundException
		if !errors.As(err, &nf) {
			t.Fatalf("GetRegistryPolicy error = %v, want RegistryPolicyNotFoundException", err)
		}
	}

	const policy = `{"Version":"2012-10-17","Statement":[{"Sid":"r","Effect":"Allow","Principal":"*","Action":"ecr:ReplicateImage"}]}`

	put, err := client.PutRegistryPolicy(ctx, &awsecr.PutRegistryPolicyInput{PolicyText: aws.String(policy)})
	if err != nil {
		t.Fatalf("PutRegistryPolicy: %v", err)
	}

	if aws.ToString(put.PolicyText) != policy || aws.ToString(put.RegistryId) != "123456789012" {
		t.Fatalf("PutRegistryPolicy echoed policy=%q registryId=%q", aws.ToString(put.PolicyText), aws.ToString(put.RegistryId))
	}

	got, err := client.GetRegistryPolicy(ctx, &awsecr.GetRegistryPolicyInput{})
	if err != nil {
		t.Fatalf("GetRegistryPolicy: %v", err)
	}

	if aws.ToString(got.PolicyText) != policy {
		t.Fatalf("GetRegistryPolicy = %q, want verbatim", aws.ToString(got.PolicyText))
	}

	if _, err := client.DeleteRegistryPolicy(ctx, &awsecr.DeleteRegistryPolicyInput{}); err != nil {
		t.Fatalf("DeleteRegistryPolicy: %v", err)
	}

	if _, err := client.GetRegistryPolicy(ctx, &awsecr.GetRegistryPolicyInput{}); err == nil {
		t.Fatal("GetRegistryPolicy after delete: expected RegistryPolicyNotFoundException")
	}
}

// TestSDKECRReplicationConfiguration exercises the aws_ecr_replication_configuration
// flow: DescribeRegistry defaults to an empty rule set, PutReplicationConfiguration
// stores rules, and DescribeRegistry reflects them verbatim.
func TestSDKECRReplicationConfiguration(t *testing.T) {
	client := newECRClient(t)
	ctx := context.Background()

	desc, err := client.DescribeRegistry(ctx, &awsecr.DescribeRegistryInput{})
	if err != nil {
		t.Fatalf("DescribeRegistry(empty): %v", err)
	}

	if desc.ReplicationConfiguration == nil || len(desc.ReplicationConfiguration.Rules) != 0 {
		t.Fatalf("DescribeRegistry empty: want 0 rules, got %+v", desc.ReplicationConfiguration)
	}

	cfg := ecrtypes.ReplicationConfiguration{Rules: []ecrtypes.ReplicationRule{{
		Destinations: []ecrtypes.ReplicationDestination{{
			Region: aws.String("us-west-2"), RegistryId: aws.String("123456789012"),
		}},
		RepositoryFilters: []ecrtypes.RepositoryFilter{{
			Filter: aws.String("prod"), FilterType: ecrtypes.RepositoryFilterTypePrefixMatch,
		}},
	}}}

	if _, err := client.PutReplicationConfiguration(ctx, &awsecr.PutReplicationConfigurationInput{
		ReplicationConfiguration: &cfg,
	}); err != nil {
		t.Fatalf("PutReplicationConfiguration: %v", err)
	}

	desc, err = client.DescribeRegistry(ctx, &awsecr.DescribeRegistryInput{})
	if err != nil {
		t.Fatalf("DescribeRegistry: %v", err)
	}

	rules := desc.ReplicationConfiguration.Rules
	if len(rules) != 1 || len(rules[0].Destinations) != 1 || len(rules[0].RepositoryFilters) != 1 {
		t.Fatalf("DescribeRegistry rules = %+v", rules)
	}

	if aws.ToString(rules[0].Destinations[0].Region) != "us-west-2" {
		t.Fatalf("destination region = %q", aws.ToString(rules[0].Destinations[0].Region))
	}

	if aws.ToString(rules[0].RepositoryFilters[0].Filter) != "prod" ||
		rules[0].RepositoryFilters[0].FilterType != ecrtypes.RepositoryFilterTypePrefixMatch {
		t.Fatalf("repository filter = %+v", rules[0].RepositoryFilters[0])
	}
}

// TestSDKECRPullThroughCacheRule exercises the aws_ecr_pull_through_cache_rule
// flow (create, describe, delete) and the PullThroughCacheRuleNotFound guard.
func TestSDKECRPullThroughCacheRule(t *testing.T) {
	client := newECRClient(t)
	ctx := context.Background()

	created, err := client.CreatePullThroughCacheRule(ctx, &awsecr.CreatePullThroughCacheRuleInput{
		EcrRepositoryPrefix: aws.String("ecr-public"),
		UpstreamRegistryUrl: aws.String("public.ecr.aws"),
	})
	if err != nil {
		t.Fatalf("CreatePullThroughCacheRule: %v", err)
	}

	if aws.ToString(created.EcrRepositoryPrefix) != "ecr-public" ||
		aws.ToString(created.UpstreamRegistryUrl) != "public.ecr.aws" ||
		aws.ToString(created.RegistryId) != "123456789012" {
		t.Fatalf("CreatePullThroughCacheRule echoed %+v", created)
	}

	// Duplicate prefix is rejected.
	if _, err := client.CreatePullThroughCacheRule(ctx, &awsecr.CreatePullThroughCacheRuleInput{
		EcrRepositoryPrefix: aws.String("ecr-public"),
		UpstreamRegistryUrl: aws.String("public.ecr.aws"),
	}); err == nil {
		t.Fatal("duplicate CreatePullThroughCacheRule: expected error")
	}

	desc, err := client.DescribePullThroughCacheRules(ctx, &awsecr.DescribePullThroughCacheRulesInput{})
	if err != nil {
		t.Fatalf("DescribePullThroughCacheRules: %v", err)
	}

	if len(desc.PullThroughCacheRules) != 1 ||
		aws.ToString(desc.PullThroughCacheRules[0].EcrRepositoryPrefix) != "ecr-public" {
		t.Fatalf("DescribePullThroughCacheRules = %+v", desc.PullThroughCacheRules)
	}

	if _, err := client.DeletePullThroughCacheRule(ctx, &awsecr.DeletePullThroughCacheRuleInput{
		EcrRepositoryPrefix: aws.String("ecr-public"),
	}); err != nil {
		t.Fatalf("DeletePullThroughCacheRule: %v", err)
	}

	// Deleting a missing rule surfaces PullThroughCacheRuleNotFoundException.
	_, err = client.DeletePullThroughCacheRule(ctx, &awsecr.DeletePullThroughCacheRuleInput{
		EcrRepositoryPrefix: aws.String("ecr-public"),
	})
	if err == nil {
		t.Fatal("DeletePullThroughCacheRule missing: expected error")
	}

	var nf *ecrtypes.PullThroughCacheRuleNotFoundException
	if !errors.As(err, &nf) {
		t.Fatalf("DeletePullThroughCacheRule missing error = %v, want PullThroughCacheRuleNotFoundException", err)
	}
}

// TestSDKECRPullThroughCacheRuleCustomRoleAndPrefix proves customRoleArn and
// upstreamRepositoryPrefix survive Create and Describe, so Terraform's
// custom_role_arn and upstream_repository_prefix do not drift.
func TestSDKECRPullThroughCacheRuleCustomRoleAndPrefix(t *testing.T) {
	client := newECRClient(t)
	ctx := context.Background()

	const role = "arn:aws:iam::123456789012:role/ptc"

	created, err := client.CreatePullThroughCacheRule(ctx, &awsecr.CreatePullThroughCacheRuleInput{
		EcrRepositoryPrefix:      aws.String("ecr-public"),
		UpstreamRegistryUrl:      aws.String("public.ecr.aws"),
		CustomRoleArn:            aws.String(role),
		UpstreamRepositoryPrefix: aws.String("library"),
	})
	if err != nil {
		t.Fatalf("CreatePullThroughCacheRule: %v", err)
	}

	if aws.ToString(created.CustomRoleArn) != role || aws.ToString(created.UpstreamRepositoryPrefix) != "library" {
		t.Fatalf("CreatePullThroughCacheRule echoed custom role %q, upstream prefix %q",
			aws.ToString(created.CustomRoleArn), aws.ToString(created.UpstreamRepositoryPrefix))
	}

	desc, err := client.DescribePullThroughCacheRules(ctx, &awsecr.DescribePullThroughCacheRulesInput{})
	if err != nil {
		t.Fatalf("DescribePullThroughCacheRules: %v", err)
	}

	if len(desc.PullThroughCacheRules) != 1 {
		t.Fatalf("DescribePullThroughCacheRules = %+v", desc.PullThroughCacheRules)
	}

	got := desc.PullThroughCacheRules[0]
	if aws.ToString(got.CustomRoleArn) != role || aws.ToString(got.UpstreamRepositoryPrefix) != "library" {
		t.Fatalf("DescribePullThroughCacheRules custom role %q, upstream prefix %q",
			aws.ToString(got.CustomRoleArn), aws.ToString(got.UpstreamRepositoryPrefix))
	}

	// A credential-only update must keep the stored custom role.
	credOnly, err := client.UpdatePullThroughCacheRule(ctx, &awsecr.UpdatePullThroughCacheRuleInput{
		EcrRepositoryPrefix: aws.String("ecr-public"),
		CredentialArn:       aws.String("arn:aws:secretsmanager:us-east-1:123456789012:secret:x"),
	})
	if err != nil {
		t.Fatalf("UpdatePullThroughCacheRule (credential only): %v", err)
	}

	if aws.ToString(credOnly.CustomRoleArn) != role {
		t.Fatalf("UpdatePullThroughCacheRule credential-only cleared custom role, got %q", aws.ToString(credOnly.CustomRoleArn))
	}

	// An update that names a role must store it.
	const newRole = "arn:aws:iam::123456789012:role/ptc-2"

	withRole, err := client.UpdatePullThroughCacheRule(ctx, &awsecr.UpdatePullThroughCacheRuleInput{
		EcrRepositoryPrefix: aws.String("ecr-public"),
		CredentialArn:       aws.String("arn:aws:secretsmanager:us-east-1:123456789012:secret:x"),
		CustomRoleArn:       aws.String(newRole),
	})
	if err != nil {
		t.Fatalf("UpdatePullThroughCacheRule (with role): %v", err)
	}

	if aws.ToString(withRole.CustomRoleArn) != newRole {
		t.Fatalf("UpdatePullThroughCacheRule did not store custom role, got %q", aws.ToString(withRole.CustomRoleArn))
	}

	// A role-only update must keep the stored credential.
	const thirdRole = "arn:aws:iam::123456789012:role/ptc-3"

	roleOnly, err := client.UpdatePullThroughCacheRule(ctx, &awsecr.UpdatePullThroughCacheRuleInput{
		EcrRepositoryPrefix: aws.String("ecr-public"),
		CustomRoleArn:       aws.String(thirdRole),
	})
	if err != nil {
		t.Fatalf("UpdatePullThroughCacheRule (role only): %v", err)
	}

	if aws.ToString(roleOnly.CustomRoleArn) != thirdRole {
		t.Fatalf("UpdatePullThroughCacheRule role-only did not store custom role, got %q", aws.ToString(roleOnly.CustomRoleArn))
	}

	if aws.ToString(roleOnly.CredentialArn) != "arn:aws:secretsmanager:us-east-1:123456789012:secret:x" {
		t.Fatalf("UpdatePullThroughCacheRule role-only cleared credential, got %q", aws.ToString(roleOnly.CredentialArn))
	}

	if aws.ToString(roleOnly.UpstreamRepositoryPrefix) != "library" {
		t.Fatalf("UpdatePullThroughCacheRule changed upstream prefix, got %q", aws.ToString(roleOnly.UpstreamRepositoryPrefix))
	}
}

// TestSDKECRValidatePullThroughCacheRule proves Validate echoes customRoleArn
// and upstreamRepositoryPrefix and reports PullThroughCacheRuleNotFound.
func TestSDKECRValidatePullThroughCacheRule(t *testing.T) {
	client := newECRClient(t)
	ctx := context.Background()

	const role = "arn:aws:iam::123456789012:role/ptc"

	if _, err := client.CreatePullThroughCacheRule(ctx, &awsecr.CreatePullThroughCacheRuleInput{
		EcrRepositoryPrefix:      aws.String("ecr-public"),
		UpstreamRegistryUrl:      aws.String("public.ecr.aws"),
		CustomRoleArn:            aws.String(role),
		UpstreamRepositoryPrefix: aws.String("library"),
	}); err != nil {
		t.Fatalf("CreatePullThroughCacheRule: %v", err)
	}

	validated, err := client.ValidatePullThroughCacheRule(ctx, &awsecr.ValidatePullThroughCacheRuleInput{
		EcrRepositoryPrefix: aws.String("ecr-public"),
	})
	if err != nil {
		t.Fatalf("ValidatePullThroughCacheRule: %v", err)
	}

	if !validated.IsValid || aws.ToString(validated.CustomRoleArn) != role ||
		aws.ToString(validated.UpstreamRepositoryPrefix) != "library" {
		t.Fatalf("ValidatePullThroughCacheRule = %+v", validated)
	}

	_, err = client.ValidatePullThroughCacheRule(ctx, &awsecr.ValidatePullThroughCacheRuleInput{
		EcrRepositoryPrefix: aws.String("missing"),
	})
	if err == nil {
		t.Fatal("ValidatePullThroughCacheRule missing: expected error")
	}

	var nf *ecrtypes.PullThroughCacheRuleNotFoundException
	if !errors.As(err, &nf) {
		t.Fatalf("ValidatePullThroughCacheRule missing error = %v, want PullThroughCacheRuleNotFoundException", err)
	}
}

// TestSDKECRPullThroughCacheRuleOmitsUnsetOptionalFields proves Create/Describe
// leave customRoleArn and upstreamRepositoryPrefix unset when the caller omitted
// them, matching Terraform's optional non-computed attributes.
func TestSDKECRPullThroughCacheRuleOmitsUnsetOptionalFields(t *testing.T) {
	client := newECRClient(t)
	ctx := context.Background()

	created, err := client.CreatePullThroughCacheRule(ctx, &awsecr.CreatePullThroughCacheRuleInput{
		EcrRepositoryPrefix: aws.String("ecr-public"),
		UpstreamRegistryUrl: aws.String("public.ecr.aws"),
	})
	if err != nil {
		t.Fatalf("CreatePullThroughCacheRule: %v", err)
	}

	if created.CustomRoleArn != nil || created.UpstreamRepositoryPrefix != nil {
		t.Fatalf("CreatePullThroughCacheRule set optional fields: role=%v prefix=%v",
			created.CustomRoleArn, created.UpstreamRepositoryPrefix)
	}

	desc, err := client.DescribePullThroughCacheRules(ctx, &awsecr.DescribePullThroughCacheRulesInput{})
	if err != nil {
		t.Fatalf("DescribePullThroughCacheRules: %v", err)
	}

	if len(desc.PullThroughCacheRules) != 1 {
		t.Fatalf("DescribePullThroughCacheRules = %+v", desc.PullThroughCacheRules)
	}

	got := desc.PullThroughCacheRules[0]
	if got.CustomRoleArn != nil || got.UpstreamRepositoryPrefix != nil {
		t.Fatalf("DescribePullThroughCacheRules set optional fields: role=%v prefix=%v",
			got.CustomRoleArn, got.UpstreamRepositoryPrefix)
	}
}

// TestSDKECRPullThroughCacheRuleRejectsInvalidOptionalFields covers AWS length
// and pattern constraints on customRoleArn and upstreamRepositoryPrefix.
func TestSDKECRPullThroughCacheRuleRejectsInvalidOptionalFields(t *testing.T) {
	client := newECRClient(t)
	ctx := context.Background()

	_, err := client.CreatePullThroughCacheRule(ctx, &awsecr.CreatePullThroughCacheRuleInput{
		EcrRepositoryPrefix:      aws.String("ecr-public"),
		UpstreamRegistryUrl:      aws.String("public.ecr.aws"),
		UpstreamRepositoryPrefix: aws.String("X"),
	})
	requireECRCode(t, err, "InvalidParameterException")

	_, err = client.CreatePullThroughCacheRule(ctx, &awsecr.CreatePullThroughCacheRuleInput{
		EcrRepositoryPrefix: aws.String("ecr-public"),
		UpstreamRegistryUrl: aws.String("public.ecr.aws"),
		CustomRoleArn:       aws.String(strings.Repeat("a", 2049)),
	})
	requireECRCode(t, err, "InvalidParameterException")
}

// TestSDKECRRegistryScanningConfiguration exercises the
// aws_ecr_registry_scanning_configuration flow: the default is BASIC with no
// rules, and Put switches it to ENHANCED with a continuous-scan rule that Get
// reflects.
func TestSDKECRRegistryScanningConfiguration(t *testing.T) {
	client := newECRClient(t)
	ctx := context.Background()

	got, err := client.GetRegistryScanningConfiguration(ctx, &awsecr.GetRegistryScanningConfigurationInput{})
	if err != nil {
		t.Fatalf("GetRegistryScanningConfiguration(default): %v", err)
	}

	if got.ScanningConfiguration == nil || got.ScanningConfiguration.ScanType != ecrtypes.ScanTypeBasic {
		t.Fatalf("default scanType = %+v, want BASIC", got.ScanningConfiguration)
	}

	if _, err := client.PutRegistryScanningConfiguration(ctx, &awsecr.PutRegistryScanningConfigurationInput{
		ScanType: ecrtypes.ScanTypeEnhanced,
		Rules: []ecrtypes.RegistryScanningRule{{
			ScanFrequency: ecrtypes.ScanFrequencyContinuousScan,
			RepositoryFilters: []ecrtypes.ScanningRepositoryFilter{{
				Filter: aws.String("*"), FilterType: ecrtypes.ScanningRepositoryFilterTypeWildcard,
			}},
		}},
	}); err != nil {
		t.Fatalf("PutRegistryScanningConfiguration: %v", err)
	}

	got, err = client.GetRegistryScanningConfiguration(ctx, &awsecr.GetRegistryScanningConfigurationInput{})
	if err != nil {
		t.Fatalf("GetRegistryScanningConfiguration: %v", err)
	}

	sc := got.ScanningConfiguration
	if sc.ScanType != ecrtypes.ScanTypeEnhanced || len(sc.Rules) != 1 ||
		sc.Rules[0].ScanFrequency != ecrtypes.ScanFrequencyContinuousScan {
		t.Fatalf("GetRegistryScanningConfiguration = %+v", sc)
	}

	if len(sc.Rules[0].RepositoryFilters) != 1 ||
		aws.ToString(sc.Rules[0].RepositoryFilters[0].Filter) != "*" {
		t.Fatalf("scanning filter = %+v", sc.Rules[0].RepositoryFilters)
	}
}
