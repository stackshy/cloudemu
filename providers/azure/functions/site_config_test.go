package functions

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

func TestSiteConfigBlobsAndPolicies(t *testing.T) {
	m := newMetaMock()
	ctx := context.Background()

	created, err := m.UpsertSiteMeta(ctx, driver.SiteMeta{
		Name: "app1", Subscription: "sub1", ResourceGroup: "rgA",
		SiteConfig: json.RawMessage(`{"http20Enabled":true}`),
	})
	if err != nil {
		t.Fatalf("upsert: %v", err)
	}

	if created.PublishingPassword == "" {
		t.Fatal("publishing password not minted on create")
	}

	if _, err := m.SetSiteConfigBlob(ctx, "sub1", "RGA", "app1", "ConnectionStrings",
		json.RawMessage(`{"db":{"value":"x","type":"Custom"}}`)); err != nil {
		t.Fatalf("set blob: %v", err)
	}

	if _, err := m.SetPublishingPolicy(ctx, "sub1", "rgA", "app1", "FTP", false); err != nil {
		t.Fatalf("set policy: %v", err)
	}

	got, err := m.GetSiteMeta(ctx, "sub1", "rgA", "app1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	if string(got.Configs["connectionstrings"]) != `{"db":{"value":"x","type":"Custom"}}` {
		t.Fatalf("connectionstrings = %s", got.Configs["connectionstrings"])
	}

	if allow, ok := got.PublishingPolicies["ftp"]; !ok || allow {
		t.Fatalf("ftp policy = %v, %v; want false", allow, ok)
	}

	// The returned copy must not alias the stored maps or bytes.
	got.Configs["connectionstrings"][0] = 'X'
	got.PublishingPolicies["ftp"] = true
	got.SiteConfig[0] = 'X'

	again, _ := m.GetSiteMeta(ctx, "sub1", "rgA", "app1")
	if again.Configs["connectionstrings"][0] != '{' || again.PublishingPolicies["ftp"] || again.SiteConfig[0] != '{' {
		t.Fatal("GetSiteMeta returned aliased state")
	}

	// A re-PUT of the site keeps the generated password and the config documents.
	if _, err := m.UpsertSiteMeta(ctx, driver.SiteMeta{Name: "app1", Subscription: "sub1", ResourceGroup: "rgA"}); err != nil {
		t.Fatalf("re-upsert: %v", err)
	}

	again, _ = m.GetSiteMeta(ctx, "sub1", "rgA", "app1")
	if again.PublishingPassword != created.PublishingPassword || again.Configs["connectionstrings"] == nil {
		t.Fatal("re-PUT lost the password or config documents")
	}

	if _, err := m.SetSiteConfigBlob(ctx, "sub1", "rgB", "app1", "logs", json.RawMessage(`{}`)); !cerrors.IsNotFound(err) {
		t.Fatalf("wrong resource group: err = %v, want NotFound", err)
	}
}

func TestIsSiteNameTaken(t *testing.T) {
	m := newMetaMock()
	ctx := context.Background()

	if m.IsSiteNameTaken(ctx, "app1") {
		t.Fatal("empty store reports name taken")
	}

	if _, err := m.UpsertSiteMeta(ctx, driver.SiteMeta{Name: "app1", Subscription: "sub1", ResourceGroup: "rgA"}); err != nil {
		t.Fatalf("upsert: %v", err)
	}

	for _, name := range []string{"app1", "APP1"} {
		if !m.IsSiteNameTaken(ctx, name) {
			t.Fatalf("%s: want taken", name)
		}
	}
}

func TestSiteConfigSnapshotRoundTrip(t *testing.T) {
	m := newMetaMock()
	ctx := context.Background()

	if _, err := m.UpsertSiteMeta(ctx, driver.SiteMeta{
		Name: "app1", Subscription: "sub1", ResourceGroup: "rgA",
		SiteConfig: json.RawMessage(`{"http20Enabled":true}`),
	}); err != nil {
		t.Fatalf("upsert: %v", err)
	}

	if _, err := m.SetSiteConfigBlob(ctx, "sub1", "rgA", "app1", "logs", json.RawMessage(`{"a":1}`)); err != nil {
		t.Fatalf("set blob: %v", err)
	}

	if _, err := m.SetPublishingPolicy(ctx, "sub1", "rgA", "app1", "scm", false); err != nil {
		t.Fatalf("set policy: %v", err)
	}

	want, _ := m.GetSiteMeta(ctx, "sub1", "rgA", "app1")

	snap, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	restored := newMetaMock()
	if err := restored.Restore(ctx, snap); err != nil {
		t.Fatalf("restore: %v", err)
	}

	got, err := restored.GetSiteMeta(ctx, "sub1", "rgA", "app1")
	if err != nil {
		t.Fatalf("get after restore: %v", err)
	}

	if string(got.SiteConfig) != string(want.SiteConfig) || string(got.Configs["logs"]) != `{"a":1}` ||
		got.PublishingPolicies["scm"] || got.PublishingPassword != want.PublishingPassword {
		t.Fatalf("restored = %+v, want %+v", got, want)
	}
}

func TestSiteDefaults(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	meta, err := m.UpsertSiteMeta(ctx, driver.SiteMeta{Name: "app", Subscription: "s", ResourceGroup: "rg"})
	require.NoError(t, err)
	assert.Equal(t, "eastus", meta.Location)
	assert.Equal(t, "functionapp", meta.Kind)
	assert.Equal(t, "Running", meta.State)

	require.NoError(t, m.CheckSiteOwner(ctx, "s", "RG", "app"))
	assert.Equal(t, driver.ReasonConflict, cerrors.ReasonOf(m.CheckSiteOwner(ctx, "s", "other", "app")))
}

func TestSiteConfigDocument(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.UpsertSiteMeta(ctx, driver.SiteMeta{Name: "app", Subscription: "s", ResourceGroup: "rg"})
	require.NoError(t, err)

	doc, err := m.SiteConfigDocument(ctx, "s", "rg", "app", "authsettings")
	require.NoError(t, err)
	assert.JSONEq(t, `{"enabled":false,"configVersion":"v1"}`, string(doc))

	_, err = m.SiteConfigDocument(ctx, "s", "rg", "app", "backup")
	assert.Equal(t, driver.ReasonNotFound, cerrors.ReasonOf(err))

	_, err = m.SetSiteConfigBlob(ctx, "s", "rg", "app", "authsettingsv2", json.RawMessage(`{}`))
	require.NoError(t, err)

	doc, err = m.SiteConfigDocument(ctx, "s", "rg", "app", "authsettings")
	require.NoError(t, err)
	assert.JSONEq(t, `{"enabled":false,"configVersion":"v2"}`, string(doc))

	_, err = m.SetSiteConfigBlob(ctx, "s", "rg", "app", "connectionStrings", json.RawMessage(`{"db":{"type":"Widget"}}`))
	assert.True(t, cerrors.IsInvalidArgument(err), "a connection string of an unknown type: %v", err)
}

func TestCheckSiteName(t *testing.T) {
	m := newTestMock()

	require.NoError(t, m.CheckSiteName("app"))
	assert.Equal(t, driver.ReasonBadRequest, cerrors.ReasonOf(m.CheckSiteName("")))
}
