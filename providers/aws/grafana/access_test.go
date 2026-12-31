package grafana_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/aws/grafana"
	"github.com/stackshy/cloudemu/v2/services/grafana/driver"
)

const (
	userA = "11111111-2222-3333-4444-555555555555"
	userB = "1234567890-11111111-2222-3333-4444-555555555555"
)

var bg = context.Background()

func createVersion(t *testing.T, m *grafana.Mock, version string) *driver.Workspace {
	t.Helper()

	w, err := m.CreateWorkspace(bg, &driver.CreateWorkspaceInput{
		AccountAccessType: driver.AccessCurrentAccount, PermissionType: driver.PermissionServiceManaged,
		AuthenticationProviders: []string{driver.AuthSAML}, GrafanaVersion: version,
	})
	requireNoError(t, err)

	return w
}

func requireException(t *testing.T, err error, want string) {
	t.Helper()

	var apiErr *cerrors.Error
	if !errors.As(err, &apiErr) || apiErr.Reason != want {
		t.Fatalf("error = %v, want %s", err, want)
	}
}

func createAccount(t *testing.T, m *grafana.Mock, ws, name string) *driver.ServiceAccount {
	t.Helper()

	sa, err := m.CreateWorkspaceServiceAccount(bg, &driver.CreateServiceAccountInput{
		WorkspaceID: ws, Name: name, Role: driver.RoleAdmin,
	})
	requireNoError(t, err)

	return sa
}

func TestAPIKeys(t *testing.T) {
	m := newMock()
	w := createVersion(t, m, "10.4")
	in := driver.CreateAPIKeyInput{WorkspaceID: w.ID, Name: "ci", Role: driver.RoleViewer, SecondsToLive: 60}

	key, err := m.CreateWorkspaceAPIKey(bg, &in)
	requireNoError(t, err)

	if !strings.HasPrefix(key, "eyJrIjoi") {
		t.Fatalf("key %q is not in Grafana's API key format", key)
	}

	_, err = m.CreateWorkspaceAPIKey(bg, &in)
	requireException(t, err, driver.ExConflict)

	for _, mutate := range []func(*driver.CreateAPIKeyInput){
		func(i *driver.CreateAPIKeyInput) { i.Name = "" },
		func(i *driver.CreateAPIKeyInput) { i.Name = strings.Repeat("a", 101) },
		func(i *driver.CreateAPIKeyInput) { i.Role = "OWNER" },
		func(i *driver.CreateAPIKeyInput) { i.SecondsToLive = 0 },
		func(i *driver.CreateAPIKeyInput) { i.SecondsToLive = 2592001 },
	} {
		bad := in
		bad.Name = "other"
		mutate(&bad)
		_, err = m.CreateWorkspaceAPIKey(bg, &bad)
		requireException(t, err, driver.ExValidation)
	}

	missing := in
	missing.WorkspaceID = "g-0000000000"
	_, err = m.CreateWorkspaceAPIKey(bg, &missing)
	requireException(t, err, driver.ExResourceNotFound)

	requireNoError(t, m.DeleteWorkspaceAPIKey(bg, w.ID, "ci"))
	requireException(t, m.DeleteWorkspaceAPIKey(bg, w.ID, "ci"), driver.ExResourceNotFound)
}

// API keys are removed in Grafana 12: none can be created there, and upgrading
// to it drops the existing ones.
func TestAPIKeysRemovedInGrafana12(t *testing.T) {
	m := newMock()

	_, err := m.CreateWorkspaceAPIKey(bg, &driver.CreateAPIKeyInput{
		WorkspaceID: createVersion(t, m, "12.4").ID, Name: "k", Role: driver.RoleViewer, SecondsToLive: 60,
	})
	requireException(t, err, driver.ExValidation)

	w := createVersion(t, m, "10.4")
	_, err = m.CreateWorkspaceAPIKey(bg, &driver.CreateAPIKeyInput{
		WorkspaceID: w.ID, Name: "k", Role: driver.RoleViewer, SecondsToLive: 60,
	})
	requireNoError(t, err)

	next := "12.4"
	requireNoError(t, m.UpdateWorkspaceConfiguration(bg, &driver.UpdateConfigurationInput{
		ID: w.ID, Configuration: "{}", GrafanaVersion: &next,
	}))
	requireException(t, m.DeleteWorkspaceAPIKey(bg, w.ID, "k"), driver.ExResourceNotFound)
}

func TestServiceAccountsAndTokens(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	m := grafana.New(config.NewOptions(config.WithClock(fc)))
	w := createWS(t, m)
	sa := createAccount(t, m, w.ID, "deployer")
	other := createAccount(t, m, w.ID, "other")

	_, err := m.CreateWorkspaceServiceAccount(bg, &driver.CreateServiceAccountInput{WorkspaceID: w.ID, Name: "deployer", Role: "ADMIN"})
	requireException(t, err, driver.ExConflict)

	_, err = m.CreateWorkspaceServiceAccount(bg, &driver.CreateServiceAccountInput{WorkspaceID: w.ID, Name: "x", Role: "admin"})
	requireException(t, err, driver.ExValidation)

	in := driver.CreateServiceAccountTokenInput{WorkspaceID: w.ID, ServiceAccountID: sa.ID, Name: "t", SecondsToLive: 60}
	token, key, err := m.CreateWorkspaceServiceAccountToken(bg, &in)
	requireNoError(t, err)

	if !regexp.MustCompile(`^glsa_[0-9A-Za-z]{32}_[0-9a-f]{8}$`).MatchString(key) {
		t.Fatalf("key %q is not in Grafana's token format", key)
	}

	if got := token.ExpiresAt.Sub(fc.Now()); got != time.Minute {
		t.Fatalf("token expires after %v, want 1m", got)
	}

	_, _, err = m.CreateWorkspaceServiceAccountToken(bg, &in)
	requireException(t, err, driver.ExConflict)

	in.ServiceAccountID = "999"
	_, _, err = m.CreateWorkspaceServiceAccountToken(bg, &in)
	requireException(t, err, driver.ExResourceNotFound)

	// An expired token stays listed until it is deleted.
	fc.Advance(time.Hour)

	tokens, _, err := m.ListWorkspaceServiceAccountTokens(bg, w.ID, sa.ID, driver.Page{})
	requireNoError(t, err)

	if len(tokens) != 1 || tokens[0] != *token {
		t.Fatalf("tokens = %+v, want %+v", tokens, token)
	}

	// A token belongs to one service account.
	requireException(t, m.DeleteWorkspaceServiceAccountToken(bg, w.ID, other.ID, token.ID), driver.ExResourceNotFound)

	// Deleting the account deletes its tokens, so the name is free again.
	requireNoError(t, m.DeleteWorkspaceServiceAccount(bg, w.ID, sa.ID))
	requireException(t, m.DeleteWorkspaceServiceAccount(bg, w.ID, sa.ID), driver.ExResourceNotFound)

	_, _, err = m.ListWorkspaceServiceAccountTokens(bg, w.ID, sa.ID, driver.Page{})
	requireException(t, err, driver.ExResourceNotFound)

	in.ServiceAccountID = other.ID
	fresh, _, err := m.CreateWorkspaceServiceAccountToken(bg, &in)
	requireNoError(t, err)

	if fresh.ID == token.ID {
		t.Fatal("token id was reused")
	}

	requireNoError(t, m.DeleteWorkspaceServiceAccountToken(bg, w.ID, other.ID, fresh.ID))
}

func TestServiceAccountQuotaAndPaging(t *testing.T) {
	m := newMock()
	w := createWS(t, m)

	for i := range 100 {
		createAccount(t, m, w.ID, fmt.Sprintf("sa-%d", i))
	}

	_, err := m.CreateWorkspaceServiceAccount(bg, &driver.CreateServiceAccountInput{WorkspaceID: w.ID, Name: "over", Role: "ADMIN"})
	requireException(t, err, driver.ExQuotaExceeded)

	var names []string

	for page := (driver.Page{MaxResults: 30}); ; {
		got, next, err := m.ListWorkspaceServiceAccounts(bg, w.ID, page)
		requireNoError(t, err)

		for _, sa := range got {
			names = append(names, sa.Name)
		}

		if page.NextToken = next; next == "" {
			break
		}
	}

	if len(names) != 100 || names[9] != "sa-9" || names[99] != "sa-99" {
		t.Fatalf("paged %d accounts, not in creation order: %v", len(names), names)
	}
}

func TestPermissions(t *testing.T) {
	m := newMock()
	w := createWS(t, m)
	update := func(action, role, id, kind string) error {
		return m.UpdatePermissions(bg, w.ID, []driver.UpdateInstruction{
			{Action: action, Role: role, Users: []driver.User{{ID: id, Type: kind}}},
		})
	}
	list := func(in driver.ListPermissionsInput) []driver.PermissionEntry {
		t.Helper()

		in.WorkspaceID = w.ID
		got, _, err := m.ListPermissions(bg, &in)
		requireNoError(t, err)

		return got
	}

	requireNoError(t, update("ADD", "ADMIN", userA, "SSO_USER"))
	requireNoError(t, update("ADD", "EDITOR", userA, "SSO_GROUP"))
	requireNoError(t, update("ADD", "VIEWER", userB, "SSO_USER"))

	if got := list(driver.ListPermissionsInput{}); len(got) != 3 {
		t.Fatalf("permissions = %+v, want 3", got)
	}

	if got := list(driver.ListPermissionsInput{UserType: "SSO_GROUP"}); len(got) != 1 || got[0].Role != "EDITOR" {
		t.Fatalf("groups = %+v, want the one EDITOR", got)
	}

	if got := list(driver.ListPermissionsInput{UserID: userA}); len(got) != 1 || got[0].Role != "ADMIN" {
		t.Fatalf("user filter = %+v, want the one ADMIN user", got)
	}

	if got := list(driver.ListPermissionsInput{GroupID: userB}); len(got) != 0 {
		t.Fatalf("group filter = %+v, want none", got)
	}

	// Revoking another role leaves the held one; adding a role replaces it.
	requireNoError(t, update("REVOKE", "EDITOR", userA, "SSO_USER"))
	requireNoError(t, update("ADD", "EDITOR", userB, "SSO_USER"))
	requireNoError(t, update("REVOKE", "EDITOR", userB, "SSO_USER"))

	if got := list(driver.ListPermissionsInput{UserType: "SSO_USER"}); len(got) != 1 || got[0].User.ID != userA || got[0].Role != "ADMIN" {
		t.Fatalf("users = %+v, want only the ADMIN", got)
	}

	requireException(t, update("SET", "ADMIN", userA, "SSO_USER"), driver.ExValidation)
	requireException(t, update("ADD", "OWNER", userA, "SSO_USER"), driver.ExValidation)
	requireException(t, update("ADD", "ADMIN", userA, "IAM_USER"), driver.ExValidation)
	requireException(t, update("ADD", "ADMIN", "alice", "SSO_USER"), driver.ExValidation)
	requireException(t, m.UpdatePermissions(bg, w.ID, make([]driver.UpdateInstruction, 21)), driver.ExValidation)
	requireException(t, m.UpdatePermissions(bg, "g-0000000000", []driver.UpdateInstruction{}), driver.ExResourceNotFound)

	_, _, err := m.ListPermissions(bg, &driver.ListPermissionsInput{WorkspaceID: w.ID, UserType: "X"})
	requireException(t, err, driver.ExValidation)
}

func TestLicense(t *testing.T) {
	m := newMock()
	w := createWS(t, m)

	got, err := m.AssociateLicense(bg, &driver.AssociateLicenseInput{WorkspaceID: w.ID, LicenseType: "ENTERPRISE", GrafanaToken: "tok"})
	requireNoError(t, err)

	if got.LicenseType != "ENTERPRISE" || got.GrafanaToken != "tok" {
		t.Fatalf("license = %q token = %q", got.LicenseType, got.GrafanaToken)
	}

	for _, licenseType := range []string{"GOLD", "", "ENTERPRISE_FREE_TRIAL"} {
		_, err = m.AssociateLicense(bg, &driver.AssociateLicenseInput{WorkspaceID: w.ID, LicenseType: licenseType})
		requireException(t, err, driver.ExValidation)
	}

	_, err = m.AssociateLicense(bg, &driver.AssociateLicenseInput{WorkspaceID: "g-0000000000", LicenseType: "ENTERPRISE"})
	requireException(t, err, driver.ExResourceNotFound)

	got, err = m.DisassociateLicense(bg, w.ID, "ENTERPRISE")
	requireNoError(t, err)

	if got.LicenseType != "" || got.GrafanaToken != "" {
		t.Fatalf("license after removal = %q token = %q", got.LicenseType, got.GrafanaToken)
	}

	_, err = m.DisassociateLicense(bg, w.ID, "ENTERPRISE")
	requireException(t, err, driver.ExValidation)
}

func TestVersions(t *testing.T) {
	m := newMock()

	all, _, err := m.ListVersions(bg, "", driver.Page{})
	requireNoError(t, err)

	if got := strings.Join(all, " "); got != "9.4 10.4 12.4 13.2" {
		t.Fatalf("versions = %s", got)
	}

	w := createVersion(t, m, "10.4")

	upgrades, _, err := m.ListVersions(bg, w.ID, driver.Page{})
	requireNoError(t, err)

	if len(upgrades) != 1 || upgrades[0] != "12.4" {
		t.Fatalf("upgrades from 10.4 = %v, want [12.4]", upgrades)
	}

	_, _, err = m.ListVersions(bg, "g-0000000000", driver.Page{})
	requireException(t, err, driver.ExResourceNotFound)

	for _, v := range []string{"9.4", "11.0", ""} { // downgrade, unknown, empty
		requireException(t, m.UpdateWorkspaceConfiguration(bg, &driver.UpdateConfigurationInput{
			ID: w.ID, Configuration: "{}", GrafanaVersion: &v,
		}), driver.ExValidation)
	}

	_, err = m.CreateWorkspace(bg, &driver.CreateWorkspaceInput{
		AccountAccessType: "CURRENT_ACCOUNT", PermissionType: "SERVICE_MANAGED",
		AuthenticationProviders: []string{"SAML"}, GrafanaVersion: "7.0",
	})
	requireException(t, err, driver.ExValidation)
}

func TestEnumAndConfigurationValidation(t *testing.T) {
	m := newMock()
	w := createWS(t, m)
	valid := driver.CreateWorkspaceInput{
		AccountAccessType: "CURRENT_ACCOUNT", PermissionType: "SERVICE_MANAGED", AuthenticationProviders: []string{"SAML"},
	}

	for _, mutate := range []func(*driver.CreateWorkspaceInput){
		func(i *driver.CreateWorkspaceInput) { i.AccountAccessType = "EVERYONE" },
		func(i *driver.CreateWorkspaceInput) { i.PermissionType = "NOBODY" },
		func(i *driver.CreateWorkspaceInput) { i.AuthenticationProviders = []string{"SAML", "LDAP"} },
		func(i *driver.CreateWorkspaceInput) { i.Configuration = "not json" },
	} {
		in := valid
		mutate(&in)
		_, err := m.CreateWorkspace(bg, &in)
		requireException(t, err, driver.ExValidation)
	}

	bad := "BAD"
	_, err := m.UpdateWorkspace(bg, &driver.UpdateWorkspaceInput{ID: w.ID, AccountAccessType: &bad})
	requireException(t, err, driver.ExValidation)
	_, err = m.UpdateWorkspace(bg, &driver.UpdateWorkspaceInput{ID: w.ID, PermissionType: &bad})
	requireException(t, err, driver.ExValidation)

	for _, cfg := range []string{"", "{", "plain text", `"` + strings.Repeat("a", 65536) + `"`} {
		requireException(t, m.UpdateWorkspaceConfiguration(bg, &driver.UpdateConfigurationInput{ID: w.ID, Configuration: cfg}),
			driver.ExValidation)
	}

	if cfg, _, _ := m.DescribeWorkspaceConfiguration(bg, w.ID); cfg != "{}" {
		t.Fatalf("a rejected update changed the configuration to %q", cfg)
	}
}

func TestNameDescriptionAndTagValidation(t *testing.T) {
	m := newMock()
	w := createVersion(t, m, "")

	create := func(name, description string, tags map[string]string) error {
		_, err := m.CreateWorkspace(bg, &driver.CreateWorkspaceInput{
			AccountAccessType: driver.AccessCurrentAccount, PermissionType: driver.PermissionServiceManaged,
			AuthenticationProviders: []string{driver.AuthSAML}, Name: name, Description: description, Tags: tags,
		})

		return err
	}

	many := map[string]string{}
	for i := range 51 {
		many[strconv.Itoa(i)] = ""
	}

	for _, name := range []string{"bad name!!", "a/b", strings.Repeat("a", 256), "ok\n"} {
		requireException(t, create(name, "", nil), driver.ExValidation)

		_, err := m.UpdateWorkspace(bg, &driver.UpdateWorkspaceInput{ID: w.ID, Name: &name})
		requireException(t, err, driver.ExValidation)
	}

	long := strings.Repeat("é", 2049)
	requireException(t, create("", long, nil), driver.ExValidation)
	_, err := m.UpdateWorkspace(bg, &driver.UpdateWorkspaceInput{ID: w.ID, Description: &long})
	requireException(t, err, driver.ExValidation)

	for _, tags := range []map[string]string{
		many, {"": "v"}, {strings.Repeat("k", 129): "v"}, {"k": strings.Repeat("v", 257)},
	} {
		requireException(t, create("", "", tags), driver.ExValidation)
		requireException(t, m.TagResource(bg, w.Arn, tags), driver.ExValidation)
	}

	delete(many, "0")
	requireNoError(t, create("Ok-1._~"+strings.Repeat("a", 248), strings.Repeat("é", 2048), many))
	requireNoError(t, create("", "", map[string]string{strings.Repeat("k", 128): strings.Repeat("v", 256)}))

	empty := ""
	_, err = m.UpdateWorkspace(bg, &driver.UpdateWorkspaceInput{ID: w.ID, Description: &empty})
	requireNoError(t, err)
}

func TestSamlConfiguration(t *testing.T) {
	m := newMock()
	w := createWS(t, m)
	saml := &driver.SamlConfiguration{
		IdpMetadata:           driver.IdpMetadata{URL: "https://idp.example.com/md"},
		RoleValues:            driver.RoleValues{Admin: []string{"admins"}},
		LoginValidityDuration: 60,
	}
	update := func(c *driver.SamlConfiguration, providers ...string) (*driver.Workspace, error) {
		return m.UpdateWorkspaceAuthentication(bg, &driver.UpdateAuthenticationInput{
			ID: w.ID, AuthenticationProviders: providers, SamlConfiguration: c,
		})
	}

	_, err := update(saml, "SAML")
	requireNoError(t, err)

	// The stored configuration is a copy, and an update without one keeps it.
	saml.RoleValues.Admin[0] = "changed"

	got, err := update(nil, "SAML", "AWS_SSO")
	requireNoError(t, err)

	if got.SamlConfiguration == nil || got.SamlConfiguration.RoleValues.Admin[0] != "admins" {
		t.Fatalf("saml configuration = %+v", got.SamlConfiguration)
	}

	for _, c := range []driver.SamlConfiguration{
		{},
		{IdpMetadata: driver.IdpMetadata{URL: "https://x", XML: "<x/>"}},
		{IdpMetadata: driver.IdpMetadata{XML: "<x/>"}, LoginValidityDuration: 43201},
		{IdpMetadata: driver.IdpMetadata{XML: "<x/>"}, AllowedOrganizations: []string{""}},
		{IdpMetadata: driver.IdpMetadata{XML: "<x/>"}, AssertionAttributes: driver.AssertionAttributes{Role: strings.Repeat("r", 257)}},
	} {
		_, err = update(&c, "SAML")
		requireException(t, err, driver.ExValidation)
	}

	_, err = update(saml, "AWS_SSO")
	requireException(t, err, driver.ExValidation)
	_, err = update(nil)
	requireException(t, err, driver.ExValidation)
	_, err = update(nil, "LDAP")
	requireException(t, err, driver.ExValidation)

	got, err = update(nil, "AWS_SSO")
	requireNoError(t, err)

	if got.SamlConfiguration != nil || got.SamlConfigurationStatus != driver.SamlNotConfigured {
		t.Fatalf("SAML survived its removal: %+v %s", got.SamlConfiguration, got.SamlConfigurationStatus)
	}
}

func TestAsyncSettleLifecycle(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	m := grafana.New(config.NewOptions(config.WithClock(fc), config.WithAsyncSettle()))
	w := createVersion(t, m, "12.4")
	id := w.ID
	requireStatus := func(want string) {
		t.Helper()

		got, err := m.DescribeWorkspace(bg, id)
		requireNoError(t, err)

		listed, _, err := m.ListWorkspaces(bg, driver.Page{})
		requireNoError(t, err)

		if got.Status != want || len(listed) != 1 || listed[0].Status != want {
			t.Fatalf("status = %s, listed = %+v, want %s", got.Status, listed, want)
		}
	}

	if w.Status != driver.StatusCreating {
		t.Fatalf("create status = %s, want CREATING", w.Status)
	}

	// A workspace cannot be changed while it is in transition.
	_, err := m.DeleteWorkspace(bg, id)
	requireException(t, err, driver.ExConflict)
	_, err = m.AssociateLicense(bg, &driver.AssociateLicenseInput{WorkspaceID: id, LicenseType: "ENTERPRISE"})
	requireException(t, err, driver.ExValidation)

	grant := []driver.UpdateInstruction{{Action: "ADD", Role: "ADMIN", Users: []driver.User{{ID: userA, Type: "SSO_USER"}}}}
	requireException(t, m.UpdatePermissions(bg, id, grant), driver.ExValidation)

	entries, _, err := m.ListPermissions(bg, &driver.ListPermissionsInput{WorkspaceID: id})
	requireNoError(t, err)

	if len(entries) != 0 {
		t.Fatalf("refused permissions were applied: %+v", entries)
	}

	fc.Advance(settle.DefaultGrafanaWorkspaceSettle - time.Millisecond)
	requireStatus(driver.StatusCreating)
	fc.Advance(time.Millisecond)
	requireStatus(driver.StatusActive)

	requireNoError(t, m.UpdatePermissions(bg, id, grant))

	next := "13.2"
	steps := map[string]func() error{
		driver.StatusUpdating: func() error {
			_, err := m.UpdateWorkspace(bg, &driver.UpdateWorkspaceInput{ID: id})
			return err
		},
		driver.StatusVersionUpdating: func() error {
			return m.UpdateWorkspaceConfiguration(bg, &driver.UpdateConfigurationInput{ID: id, Configuration: "{}", GrafanaVersion: &next})
		},
		driver.StatusUpgrading: func() error {
			_, err := m.AssociateLicense(bg, &driver.AssociateLicenseInput{WorkspaceID: id, LicenseType: "ENTERPRISE"})
			return err
		},
	}
	for status, run := range steps {
		requireNoError(t, run())
		requireStatus(status)
		fc.Advance(settle.DefaultGrafanaWorkspaceSettle)
		requireStatus(driver.StatusActive)
	}

	_, err = m.DeleteWorkspace(bg, id)
	requireNoError(t, err)
	requireStatus(driver.StatusDeleting)
	requireException(t, m.UpdatePermissions(bg, id, grant), driver.ExValidation)

	// A snapshot taken now does not bring the workspace back.
	data, err := snapshottest.Take(bg, m, snapshot.Options{})
	requireNoError(t, err)

	if strings.Contains(string(data.State), id) {
		t.Fatal("snapshot holds a workspace that is being deleted")
	}

	fc.Advance(settle.DefaultGrafanaWorkspaceSettle)

	_, err = m.DescribeWorkspace(bg, id)
	requireException(t, err, driver.ExResourceNotFound)
	requireException(t, m.TagResource(bg, w.Arn, map[string]string{"a": "b"}), driver.ExResourceNotFound)

	if listed, _, _ := m.ListWorkspaces(bg, driver.Page{}); len(listed) != 0 {
		t.Fatalf("deleted workspace is still listed: %+v", listed)
	}
}

func TestSnapshotKeepsAccessButNoSecrets(t *testing.T) {
	src := newMock()
	w := createVersion(t, src, "10.4")
	sa := createAccount(t, src, w.ID, "deployer")

	token, tokenKey, err := src.CreateWorkspaceServiceAccountToken(bg, &driver.CreateServiceAccountTokenInput{
		WorkspaceID: w.ID, ServiceAccountID: sa.ID, Name: "t", SecondsToLive: 60,
	})
	requireNoError(t, err)

	apiKey, err := src.CreateWorkspaceAPIKey(bg, &driver.CreateAPIKeyInput{
		WorkspaceID: w.ID, Name: "k", Role: "VIEWER", SecondsToLive: 60,
	})
	requireNoError(t, err)
	requireNoError(t, src.UpdatePermissions(bg, w.ID, []driver.UpdateInstruction{
		{Action: "ADD", Role: "ADMIN", Users: []driver.User{{ID: userA, Type: "SSO_USER"}}},
	}))

	data, err := snapshottest.Take(bg, src, snapshot.Options{})
	requireNoError(t, err)

	if strings.Contains(string(data.State), tokenKey) || strings.Contains(string(data.State), apiKey) {
		t.Fatal("snapshot contains a secret")
	}

	dst := newMock()
	requireNoError(t, dst.Restore(bg, data))

	tokens, _, err := dst.ListWorkspaceServiceAccountTokens(bg, w.ID, sa.ID, driver.Page{})
	requireNoError(t, err)

	if len(tokens) != 1 || !tokens[0].ExpiresAt.Equal(token.ExpiresAt) {
		t.Fatalf("restored tokens = %+v", tokens)
	}

	entries, _, err := dst.ListPermissions(bg, &driver.ListPermissionsInput{WorkspaceID: w.ID})
	requireNoError(t, err)

	if len(entries) != 1 {
		t.Fatalf("restored permissions = %+v", entries)
	}

	if next := createAccount(t, dst, w.ID, "second"); next.ID == sa.ID || next.ID == token.ID {
		t.Fatalf("id %s was reused after restore", next.ID)
	}

	requireNoError(t, dst.DeleteWorkspaceAPIKey(bg, w.ID, "k"))
}

// A snapshot written before access state existed still loads and is writable.
func TestRestoreOldSnapshot(t *testing.T) {
	m := newMock()
	requireNoError(t, m.Restore(bg, snapshot.Segment{State: json.RawMessage(
		`{"workspaces":{"g-0123456789":{"ID":"g-0123456789","Status":"ACTIVE","GrafanaVersion":"9.4","Configuration":"{}"}}}`)}))

	accounts, _, err := m.ListWorkspaceServiceAccounts(bg, "g-0123456789", driver.Page{})
	requireNoError(t, err)

	if len(accounts) != 0 {
		t.Fatalf("accounts = %+v", accounts)
	}

	createAccount(t, m, "g-0123456789", "first")
}

func TestConcurrentAccess(t *testing.T) {
	m := newMock()
	w := createWS(t, m)

	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		created int
	)

	for i := range 8 {
		wg.Add(1)

		go func() {
			defer wg.Done()

			_, err := m.CreateWorkspaceServiceAccount(bg, &driver.CreateServiceAccountInput{WorkspaceID: w.ID, Name: "same", Role: "ADMIN"})
			if err == nil {
				mu.Lock()
				created++
				mu.Unlock()
			}

			_ = m.TagResource(bg, w.Arn, map[string]string{fmt.Sprint(i): "v"})
			_, _ = m.DescribeWorkspace(bg, w.ID)
			_, _, _ = m.ListWorkspaceServiceAccounts(bg, w.ID, driver.Page{})
			_, _ = snapshottest.Take(bg, m, snapshot.Options{})
		}()
	}

	wg.Wait()

	if created != 1 {
		t.Fatalf("%d concurrent creates of one name succeeded, want 1", created)
	}
}
