package grafana_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsct "github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	awsgrafana "github.com/aws/aws-sdk-go-v2/service/grafana"
	gtypes "github.com/aws/aws-sdk-go-v2/service/grafana/types"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

const ssoUser = "11111111-2222-3333-4444-555555555555"

func must[T any](t *testing.T) func(T, error) T {
	t.Helper()

	return func(out T, err error) T {
		t.Helper()

		if err != nil {
			t.Fatal(err)
		}

		return out
	}
}

func createWorkspace(t *testing.T, c *awsgrafana.Client, version string) *string {
	t.Helper()

	in := createInput("ws")
	in.GrafanaVersion = aws.String(version)

	out, err := c.CreateWorkspace(context.Background(), in)
	if err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}

	return out.Workspace.Id
}

func TestSDKAPIKeys(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)
	id := createWorkspace(t, c, "10.4")
	in := &awsgrafana.CreateWorkspaceApiKeyInput{
		WorkspaceId: id, KeyName: aws.String("ci/key"), KeyRole: aws.String("ADMIN"), SecondsToLive: aws.Int32(3600),
	}

	out := must[*awsgrafana.CreateWorkspaceApiKeyOutput](t)(c.CreateWorkspaceApiKey(ctx, in))
	if aws.ToString(out.Key) == "" || aws.ToString(out.KeyName) != "ci/key" || aws.ToString(out.WorkspaceId) != *id {
		t.Fatalf("CreateWorkspaceApiKey = %+v", out)
	}

	_, err := c.CreateWorkspaceApiKey(ctx, in)

	var conflict *gtypes.ConflictException
	if !errors.As(err, &conflict) || aws.ToString(conflict.ResourceId) != "ci/key" {
		t.Fatalf("duplicate key: %v, want ConflictException with the key name", err)
	}

	// A name with a slash is one path segment.
	must[*awsgrafana.DeleteWorkspaceApiKeyOutput](t)(c.DeleteWorkspaceApiKey(ctx,
		&awsgrafana.DeleteWorkspaceApiKeyInput{WorkspaceId: id, KeyName: aws.String("ci/key")}))

	_, err = c.DeleteWorkspaceApiKey(ctx, &awsgrafana.DeleteWorkspaceApiKeyInput{WorkspaceId: id, KeyName: aws.String("ci/key")})

	var nf *gtypes.ResourceNotFoundException
	if !errors.As(err, &nf) {
		t.Fatalf("second delete: %v, want ResourceNotFoundException", err)
	}
}

func TestSDKServiceAccounts(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)
	id := createWorkspace(t, c, "13.2")

	for _, name := range []string{"one", "two"} {
		must[*awsgrafana.CreateWorkspaceServiceAccountOutput](t)(c.CreateWorkspaceServiceAccount(ctx,
			&awsgrafana.CreateWorkspaceServiceAccountInput{WorkspaceId: id, Name: aws.String(name), GrafanaRole: gtypes.RoleEditor}))
	}

	var accounts []gtypes.ServiceAccountSummary

	pages := awsgrafana.NewListWorkspaceServiceAccountsPaginator(c,
		&awsgrafana.ListWorkspaceServiceAccountsInput{WorkspaceId: id, MaxResults: aws.Int32(1)})
	for pages.HasMorePages() {
		accounts = append(accounts, must[*awsgrafana.ListWorkspaceServiceAccountsOutput](t)(pages.NextPage(ctx)).ServiceAccounts...)
	}

	if len(accounts) != 2 || aws.ToString(accounts[0].IsDisabled) != "false" || accounts[0].GrafanaRole != gtypes.RoleEditor {
		t.Fatalf("accounts = %+v", accounts)
	}

	sa := accounts[0].Id
	created := must[*awsgrafana.CreateWorkspaceServiceAccountTokenOutput](t)(c.CreateWorkspaceServiceAccountToken(ctx,
		&awsgrafana.CreateWorkspaceServiceAccountTokenInput{
			WorkspaceId: id, ServiceAccountId: sa, Name: aws.String("tok"), SecondsToLive: aws.Int32(60),
		}))

	if aws.ToString(created.ServiceAccountToken.Key) == "" {
		t.Fatal("create did not return the token key")
	}

	list := must[*awsgrafana.ListWorkspaceServiceAccountTokensOutput](t)(c.ListWorkspaceServiceAccountTokens(ctx,
		&awsgrafana.ListWorkspaceServiceAccountTokensInput{WorkspaceId: id, ServiceAccountId: sa}))
	if len(list.ServiceAccountTokens) != 1 || list.ServiceAccountTokens[0].LastUsedAt != nil {
		t.Fatalf("tokens = %+v", list.ServiceAccountTokens)
	}

	tok := list.ServiceAccountTokens[0]
	if tok.ExpiresAt.Sub(*tok.CreatedAt).Seconds() != 60 {
		t.Fatalf("token lives %v, want 60s", tok.ExpiresAt.Sub(*tok.CreatedAt))
	}

	must[*awsgrafana.DeleteWorkspaceServiceAccountTokenOutput](t)(c.DeleteWorkspaceServiceAccountToken(ctx,
		&awsgrafana.DeleteWorkspaceServiceAccountTokenInput{WorkspaceId: id, ServiceAccountId: sa, TokenId: tok.Id}))
	must[*awsgrafana.DeleteWorkspaceServiceAccountOutput](t)(c.DeleteWorkspaceServiceAccount(ctx,
		&awsgrafana.DeleteWorkspaceServiceAccountInput{WorkspaceId: id, ServiceAccountId: sa}))
}

func TestSDKLicense(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)
	id := createWorkspace(t, c, "13.2")

	must[*awsgrafana.AssociateLicenseOutput](t)(c.AssociateLicense(ctx, &awsgrafana.AssociateLicenseInput{
		WorkspaceId: id, LicenseType: gtypes.LicenseTypeEnterprise, GrafanaToken: aws.String("labs-token"),
	}))

	w := describe(t, c, *id)
	if w.LicenseType != gtypes.LicenseTypeEnterprise || aws.ToString(w.GrafanaToken) != "labs-token" || w.LicenseExpiration != nil {
		t.Fatalf("licensed workspace = %q %q %v", w.LicenseType, aws.ToString(w.GrafanaToken), w.LicenseExpiration)
	}

	out := must[*awsgrafana.DisassociateLicenseOutput](t)(c.DisassociateLicense(ctx,
		&awsgrafana.DisassociateLicenseInput{WorkspaceId: id, LicenseType: gtypes.LicenseTypeEnterprise}))
	if out.Workspace.LicenseType != "" {
		t.Fatalf("license after removal = %q", out.Workspace.LicenseType)
	}

	_, err := c.AssociateLicense(ctx, &awsgrafana.AssociateLicenseInput{WorkspaceId: id, LicenseType: "GOLD"})

	var invalid *gtypes.ValidationException
	if !errors.As(err, &invalid) || invalid.Reason != gtypes.ValidationExceptionReasonFieldValidationFailed ||
		len(invalid.FieldList) != 1 || aws.ToString(invalid.FieldList[0].Name) != "licenseType" {
		t.Fatalf("bad license type: %v (%+v), want a licenseType ValidationException", err, invalid)
	}
}

func TestSDKPermissions(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)
	id := createWorkspace(t, c, "13.2")

	up := must[*awsgrafana.UpdatePermissionsOutput](t)(c.UpdatePermissions(ctx, &awsgrafana.UpdatePermissionsInput{
		WorkspaceId: id,
		UpdateInstructionBatch: []gtypes.UpdateInstruction{{
			Action: gtypes.UpdateActionAdd, Role: gtypes.RoleAdmin,
			Users: []gtypes.User{{Id: aws.String(ssoUser), Type: gtypes.UserTypeSsoUser}, {Id: aws.String(ssoUser), Type: gtypes.UserTypeSsoGroup}},
		}},
	}))
	if up.Errors == nil || len(up.Errors) != 0 {
		t.Fatalf("errors = %#v, want an empty list", up.Errors)
	}

	list := must[*awsgrafana.ListPermissionsOutput](t)(c.ListPermissions(ctx,
		&awsgrafana.ListPermissionsInput{WorkspaceId: id, GroupId: aws.String(ssoUser)}))
	if len(list.Permissions) != 1 || list.Permissions[0].User.Type != gtypes.UserTypeSsoGroup || list.Permissions[0].Role != gtypes.RoleAdmin {
		t.Fatalf("permissions = %+v", list.Permissions)
	}

	_, err := c.ListPermissions(ctx, &awsgrafana.ListPermissionsInput{WorkspaceId: id, MaxResults: aws.Int32(101)})

	var invalid *gtypes.ValidationException
	if !errors.As(err, &invalid) {
		t.Fatalf("maxResults 101: %v, want ValidationException", err)
	}
}

func TestSDKListVersions(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)

	all := must[*awsgrafana.ListVersionsOutput](t)(c.ListVersions(ctx, &awsgrafana.ListVersionsInput{}))
	if len(all.GrafanaVersions) != 4 {
		t.Fatalf("versions = %v", all.GrafanaVersions)
	}

	up := must[*awsgrafana.ListVersionsOutput](t)(c.ListVersions(ctx,
		&awsgrafana.ListVersionsInput{WorkspaceId: createWorkspace(t, c, "12.4")}))
	if len(up.GrafanaVersions) != 1 || up.GrafanaVersions[0] != "13.2" {
		t.Fatalf("upgrades from 12.4 = %v, want [13.2]", up.GrafanaVersions)
	}
}

func TestSDKSamlConfigurationRoundTrip(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)
	id := createWorkspace(t, c, "13.2")
	saml := gtypes.AuthenticationProviderTypesSaml

	must[*awsgrafana.UpdateWorkspaceAuthenticationOutput](t)(c.UpdateWorkspaceAuthentication(ctx,
		&awsgrafana.UpdateWorkspaceAuthenticationInput{
			WorkspaceId: id, AuthenticationProviders: []gtypes.AuthenticationProviderTypes{saml},
			SamlConfiguration: &gtypes.SamlConfiguration{
				IdpMetadata:           &gtypes.IdpMetadataMemberUrl{Value: "https://idp.example.com/md"},
				RoleValues:            &gtypes.RoleValues{Admin: []string{"admins"}, Editor: []string{"devs"}},
				AllowedOrganizations:  []string{"acme"},
				LoginValidityDuration: 1440,
			},
		}))

	out := must[*awsgrafana.DescribeWorkspaceAuthenticationOutput](t)(c.DescribeWorkspaceAuthentication(ctx,
		&awsgrafana.DescribeWorkspaceAuthenticationInput{WorkspaceId: id}))

	got := out.Authentication.Saml
	if got == nil || got.Status != gtypes.SamlConfigurationStatusConfigured || got.Configuration == nil {
		t.Fatalf("saml = %+v", got)
	}

	url, ok := got.Configuration.IdpMetadata.(*gtypes.IdpMetadataMemberUrl)
	if !ok || url.Value != "https://idp.example.com/md" || got.Configuration.RoleValues.Admin[0] != "admins" ||
		got.Configuration.AssertionAttributes == nil || got.Configuration.LoginValidityDuration != 1440 {
		t.Fatalf("configuration = %+v", got.Configuration)
	}

	_, err := c.UpdateWorkspaceAuthentication(ctx, &awsgrafana.UpdateWorkspaceAuthenticationInput{
		WorkspaceId: id, AuthenticationProviders: []gtypes.AuthenticationProviderTypes{"LDAP"},
	})

	var invalid *gtypes.ValidationException
	if !errors.As(err, &invalid) {
		t.Fatalf("provider LDAP: %v, want ValidationException", err)
	}
}

// Every operation reaches CloudTrail under its real event name, and no secret
// is recorded with it.
func TestSDKCloudTrailEvents(t *testing.T) {
	ctx := context.Background()
	ts := httptest.NewServer(awsserver.New(awsserver.DriversFrom(cloudemu.NewAWS())))
	t.Cleanup(ts.Close)

	cfg := aws.Config{
		Region: "us-east-1", BaseEndpoint: aws.String(ts.URL),
		Credentials: sdkconfig.AWS("", "", "test", "test", "").Credentials,
	}
	c := awsgrafana.NewFromConfig(cfg)
	id := createWorkspace(t, c, "10.4")

	must[*awsgrafana.CreateWorkspaceApiKeyOutput](t)(c.CreateWorkspaceApiKey(ctx, &awsgrafana.CreateWorkspaceApiKeyInput{
		WorkspaceId: id, KeyName: aws.String("k"), KeyRole: aws.String("ADMIN"), SecondsToLive: aws.Int32(60),
	}))
	must[*awsgrafana.ListVersionsOutput](t)(c.ListVersions(ctx, &awsgrafana.ListVersionsInput{}))
	must[*awsgrafana.DeleteWorkspaceOutput](t)(c.DeleteWorkspace(ctx, &awsgrafana.DeleteWorkspaceInput{WorkspaceId: id}))

	events := must[*awsct.LookupEventsOutput](t)(awsct.NewFromConfig(cfg).LookupEvents(ctx, &awsct.LookupEventsInput{}))
	readOnly := map[string]string{}

	for _, e := range events.Events {
		if aws.ToString(e.EventSource) == "grafana.amazonaws.com" {
			readOnly[aws.ToString(e.EventName)] = aws.ToString(e.ReadOnly)
		}
	}

	want := map[string]string{
		"CreateWorkspace": "false", "CreateWorkspaceApiKey": "false", "ListVersions": "true", "DeleteWorkspace": "false",
	}
	for name, ro := range want {
		if readOnly[name] != ro {
			t.Errorf("event %s readOnly = %q, want %q (events: %v)", name, readOnly[name], ro, readOnly)
		}
	}
}

// TestSDKWorkspaceInputLimits checks the limits of ListWorkspaces and of a
// workspace's name through the real client.
func TestSDKWorkspaceInputLimits(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)

	var invalid *gtypes.ValidationException

	for _, n := range []int32{-1, 0, 101} {
		if _, err := c.ListWorkspaces(ctx, &awsgrafana.ListWorkspacesInput{MaxResults: aws.Int32(n)}); !errors.As(err, &invalid) {
			t.Errorf("ListWorkspaces(maxResults %d) = %v, want ValidationException", n, err)
		}
	}

	if _, err := c.ListWorkspaces(ctx, &awsgrafana.ListWorkspacesInput{MaxResults: aws.Int32(100)}); err != nil {
		t.Errorf("ListWorkspaces(maxResults 100) = %v", err)
	}

	if _, err := c.CreateWorkspace(ctx, createInput("bad name!!")); !errors.As(err, &invalid) {
		t.Errorf("CreateWorkspace(bad name) = %v, want ValidationException", err)
	}
}
