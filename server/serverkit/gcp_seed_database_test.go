package serverkit

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	gcpfirestore "cloud.google.com/go/firestore"
	"google.golang.org/api/option"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/firestorevalue"
	"github.com/stackshy/cloudemu/v2/seed"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

const seedFirestoreProject = "seed-project"

const seedFirestoreFixture = `{
	"tables": [{
		"name": "users",
		"partitionKey": "id",
		"items": [{"id": "u1", "name": "Ada"}]
	}]
}`

type seedFirestoreDocument struct {
	Name   string `json:"name"`
	Fields map[string]struct {
		StringValue string `json:"stringValue"`
	} `json:"fields"`
}

type seedFirestoreListResponse struct {
	Documents []seedFirestoreDocument `json:"documents"`
}

type seedFirestoreQueryResult struct {
	Document *seedFirestoreDocument `json:"document"`
}

func seedFirestoreApp(t *testing.T, initDir string) *App {
	t.Helper()

	return newTestApp(t, Config{
		Providers:   []string{providerGCP},
		Host:        "127.0.0.1",
		Ports:       map[string]string{providerGCP: "0"},
		Admin:       true,
		InitDir:     initDir,
		BaseOptions: []config.Option{config.WithProjectID(seedFirestoreProject)},
		Out:         io.Discard,
	})
}

func TestGCPSeedDatabaseUsesFirestoreNamespaceAndDocumentID(t *testing.T) {
	ctx := t.Context()
	cloud := cloudemu.NewGCP(config.WithProjectID(seedFirestoreProject))
	database := newGCPSeedDatabase(cloud.Firestore.Mock, cloud.ProjectID)
	original := map[string]any{"id": "u1", "name": "Ada"}
	fixtures := seed.Fixtures{Tables: []seed.Table{{
		Name:         "users",
		PartitionKey: "id",
		Items:        []map[string]any{original},
	}}}

	if err := seed.Apply(ctx, fixtures, seed.Target{Database: database}); err != nil {
		t.Fatalf("seed.Apply: %v", err)
	}

	collection := seedFirestoreProject + "\x00(default)\x00users"
	tables, err := cloud.Firestore.Mock.ListTables(ctx)
	if err != nil || len(tables) != 1 || tables[0] != collection {
		t.Fatalf("collections = %q, err %v; want [%q]", tables, err, collection)
	}

	item, err := cloud.Firestore.Mock.GetItem(ctx, collection, map[string]any{firestorevalue.KeyID: "u1"})
	if err != nil {
		t.Fatalf("GetItem: %v", err)
	}
	if item[firestorevalue.KeyID] != "u1" || item["id"] != "u1" || item["name"] != "Ada" {
		t.Fatalf("stored item = %#v, want internal id, original id, and name", item)
	}
	if _, mutated := original[firestorevalue.KeyID]; mutated {
		t.Fatalf("fixture item was mutated: %#v", original)
	}
}

func TestGCPSeedDatabaseMapsItemsWhenCollectionAlreadyExists(t *testing.T) {
	ctx := t.Context()
	cloud := cloudemu.NewGCP(config.WithProjectID(seedFirestoreProject))
	collection := seedFirestoreProject + "\x00(default)\x00users"

	if err := cloud.Firestore.Mock.CreateTable(ctx, dbdriver.TableConfig{
		Name: collection, PartitionKey: firestorevalue.KeyID,
	}); err != nil {
		t.Fatalf("pre-create collection: %v", err)
	}

	fixtures := seed.Fixtures{Tables: []seed.Table{{
		Name:         "users",
		PartitionKey: "id",
		Items:        []map[string]any{{"id": "u2", "name": "Grace"}},
	}}}
	target := seed.Target{Database: newGCPSeedDatabase(cloud.Firestore.Mock, cloud.ProjectID)}

	if err := seed.Apply(ctx, fixtures, target, seed.IgnoreExisting()); err != nil {
		t.Fatalf("seed.Apply with existing collection: %v", err)
	}

	item, err := cloud.Firestore.Mock.GetItem(ctx, collection, map[string]any{firestorevalue.KeyID: "u2"})
	if err != nil || item["name"] != "Grace" {
		t.Fatalf("GetItem after duplicate create = %#v, err %v", item, err)
	}
}

func TestGCPSeedDatabasePreservesExistingCreateTime(t *testing.T) {
	ctx := t.Context()
	cloud := cloudemu.NewGCP(config.WithProjectID(seedFirestoreProject))
	database := newGCPSeedDatabase(cloud.Firestore.Mock, cloud.ProjectID)
	collection := seedFirestoreProject + "\x00(default)\x00users"

	if err := database.CreateTable(ctx, dbdriver.TableConfig{
		Name: "users", PartitionKey: "id",
	}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	created := time.Date(2020, time.January, 2, 3, 4, 5, 0, time.UTC)
	previousUpdate := created.Add(time.Hour)
	if err := cloud.Firestore.Mock.PutItem(ctx, collection, map[string]any{
		firestorevalue.KeyID:         "u1",
		firestorevalue.KeyCreateTime: created,
		firestorevalue.KeyUpdateTime: previousUpdate,
		"name":                       "Old",
	}); err != nil {
		t.Fatalf("seed existing document: %v", err)
	}

	fixtures := seed.Fixtures{Tables: []seed.Table{{
		Name:         "users",
		PartitionKey: "id",
		Items:        []map[string]any{{"id": "u1", "name": "Ada"}},
	}}}
	if err := seed.Apply(ctx, fixtures, seed.Target{Database: database}, seed.IgnoreExisting()); err != nil {
		t.Fatalf("seed.Apply over existing document: %v", err)
	}

	item, err := cloud.Firestore.Mock.GetItem(ctx, collection, map[string]any{firestorevalue.KeyID: "u1"})
	if err != nil {
		t.Fatalf("GetItem: %v", err)
	}
	if item["name"] != "Ada" {
		t.Fatalf("name = %v, want Ada", item["name"])
	}

	gotCreated, ok := item[firestorevalue.KeyCreateTime].(time.Time)
	if !ok || !gotCreated.Equal(created) {
		t.Fatalf("createTime = %#v, want %v", item[firestorevalue.KeyCreateTime], created)
	}

	gotUpdated, ok := item[firestorevalue.KeyUpdateTime].(time.Time)
	if !ok || !gotUpdated.After(previousUpdate) {
		t.Fatalf("updateTime = %#v, want a time after %v", item[firestorevalue.KeyUpdateTime], previousUpdate)
	}
}

func TestGCPSeedDatabaseUsesProviderClockAndCommitOrder(t *testing.T) {
	ctx := t.Context()
	seededAt := time.Date(2025, time.January, 2, 3, 4, 5, 0, time.UTC)
	clock := config.NewFakeClock(seededAt)
	cloud := cloudemu.NewGCP(
		config.WithProjectID(seedFirestoreProject),
		config.WithClock(clock),
	)
	database := newGCPSeedDatabase(cloud.Firestore.Mock, cloud.ProjectID)
	fixtures := seed.Fixtures{Tables: []seed.Table{{
		Name:         "users",
		PartitionKey: "id",
		Items:        []map[string]any{{"id": "u1", "name": "Ada"}},
	}}}

	if err := seed.Apply(ctx, fixtures, seed.Target{Database: database}); err != nil {
		t.Fatalf("seed.Apply: %v", err)
	}

	collection := seedFirestoreProject + "\x00(default)\x00users"
	key := map[string]any{firestorevalue.KeyID: "u1"}
	seeded, err := cloud.Firestore.Mock.GetItem(ctx, collection, key)
	if err != nil {
		t.Fatalf("GetItem after seed: %v", err)
	}

	seededCreate, createOK := seeded[firestorevalue.KeyCreateTime].(time.Time)
	seededUpdate, updateOK := seeded[firestorevalue.KeyUpdateTime].(time.Time)
	if !createOK || !seededCreate.Equal(seededAt) || !updateOK || !seededUpdate.Equal(seededAt) {
		t.Fatalf("seeded times = create %#v, update %#v; want both %v",
			seeded[firestorevalue.KeyCreateTime], seeded[firestorevalue.KeyUpdateTime], seededAt)
	}

	committed, err := cloud.Firestore.Mock.Commit(ctx, dbdriver.FirestoreCommit{
		Project:  seedFirestoreProject,
		Database: dbdriver.FirestoreDefaultDatabase,
		Writes: []dbdriver.FirestoreWrite{{
			FirestoreDocument: dbdriver.FirestoreDocument{Collection: "users", ID: "u1"},
			Kind:              dbdriver.FirestoreUpdate,
			Fields:            map[string]any{"id": "u1", "name": "Updated"},
		}},
	})
	if err != nil {
		t.Fatalf("Commit after seed: %v", err)
	}

	updated, err := cloud.Firestore.Mock.GetItem(ctx, collection, key)
	if err != nil {
		t.Fatalf("GetItem after Commit: %v", err)
	}

	updatedCreate, createOK := updated[firestorevalue.KeyCreateTime].(time.Time)
	updatedUpdate, updateOK := updated[firestorevalue.KeyUpdateTime].(time.Time)
	if !createOK || !updatedCreate.Equal(seededCreate) {
		t.Fatalf("createTime after Commit = %#v, want preserved %v", updated[firestorevalue.KeyCreateTime], seededCreate)
	}
	if !updateOK || !updatedUpdate.Equal(committed.CommitTime) || !updatedUpdate.After(seededUpdate) {
		t.Fatalf("updateTime after Commit = %#v, want commit time %v after %v",
			updated[firestorevalue.KeyUpdateTime], committed.CommitTime, seededUpdate)
	}
}

func TestGCPSeedDatabaseRejectsInvalidDocumentIDs(t *testing.T) {
	tests := []struct {
		name            string
		id              string
		invalidArgument bool
	}{
		{name: "empty", id: ""},
		{name: "slash", id: "a/b", invalidArgument: true},
		{name: "single dot", id: ".", invalidArgument: true},
		{name: "double dot", id: "..", invalidArgument: true},
		{name: "invalid UTF-8", id: string([]byte{0xff}), invalidArgument: true},
		{name: "reserved", id: "__reserved__", invalidArgument: true},
		{name: "too long", id: strings.Repeat("x", firestorevalue.MaxResourceIDBytes+1), invalidArgument: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			cloud := cloudemu.NewGCP(config.WithProjectID(seedFirestoreProject))
			database := newGCPSeedDatabase(cloud.Firestore.Mock, cloud.ProjectID)
			fixtures := seed.Fixtures{Tables: []seed.Table{{
				Name:         "users",
				PartitionKey: "id",
				Items:        []map[string]any{{"id": tc.id, "name": "Ada"}},
			}}}

			err := seed.Apply(ctx, fixtures, seed.Target{Database: database})
			if err == nil {
				t.Fatal("seed.Apply succeeded, want invalid document ID rejection")
			}
			if tc.id == "" {
				if !strings.Contains(err.Error(), "empty partition key") {
					t.Fatalf("seed.Apply error = %v, want empty partition key rejection", err)
				}
			} else if !cerrors.IsInvalidArgument(err) {
				t.Fatalf("seed.Apply error = %v, want InvalidArgument", err)
			}

			collection := seedFirestoreProject + "\x00(default)\x00users"
			if _, getErr := cloud.Firestore.Mock.GetItem(ctx, collection,
				map[string]any{firestorevalue.KeyID: tc.id}); !cerrors.IsNotFound(getErr) {
				t.Fatalf("GetItem error = %v, want NotFound so the invalid ID was not stored", getErr)
			}
		})
	}
}

func TestGCPSeedDatabaseRejectedCreateKeepsPartitionKey(t *testing.T) {
	ctx := t.Context()
	cloud := cloudemu.NewGCP(config.WithProjectID(seedFirestoreProject))
	database := newGCPSeedDatabase(cloud.Firestore.Mock, cloud.ProjectID)

	if err := database.CreateTable(ctx, dbdriver.TableConfig{
		Name: "users", PartitionKey: "id",
	}); err != nil {
		t.Fatalf("first CreateTable: %v", err)
	}

	err := database.CreateTable(ctx, dbdriver.TableConfig{
		Name: "users", PartitionKey: "slug",
	})
	if !cerrors.IsAlreadyExists(err) {
		t.Fatalf("duplicate CreateTable error = %v, want AlreadyExists", err)
	}

	if err := database.PutItem(ctx, "users", map[string]any{"id": "u1", "name": "Ada"}); err != nil {
		t.Fatalf("PutItem after rejected CreateTable: %v", err)
	}
}

func TestGCPSeedDatabaseRejectsSortKey(t *testing.T) {
	ctx := t.Context()
	cloud := cloudemu.NewGCP(config.WithProjectID(seedFirestoreProject))
	database := newGCPSeedDatabase(cloud.Firestore.Mock, cloud.ProjectID)
	fixtures := seed.Fixtures{Tables: []seed.Table{{
		Name:         "users",
		PartitionKey: "id",
		SortKey:      "version",
		Items: []map[string]any{
			{"id": "u1", "version": "v1"},
			{"id": "u1", "version": "v2"},
		},
	}}}

	err := seed.Apply(ctx, fixtures, seed.Target{Database: database})
	if err == nil || !strings.Contains(err.Error(), `sort key "version"`) {
		t.Fatalf("seed.Apply error = %v, want clear sort-key rejection", err)
	}

	tables, listErr := cloud.Firestore.Mock.ListTables(ctx)
	if listErr != nil || len(tables) != 0 {
		t.Fatalf("collections after rejected seed = %q, err %v; want none", tables, listErr)
	}
}

func assertFirestoreDocument(t *testing.T, h http.Handler, path string) {
	t.Helper()

	rec := adminDo(h, http.MethodGet, path, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d %s", path, rec.Code, rec.Body.String())
	}

	var doc seedFirestoreDocument
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("decode GET %s: %v", path, err)
	}

	wantName := "projects/" + seedFirestoreProject + "/databases/(default)/documents/users/u1"
	if doc.Name != wantName {
		t.Fatalf("document name = %q, want %q", doc.Name, wantName)
	}
	if doc.Fields["id"].StringValue != "u1" || doc.Fields["name"].StringValue != "Ada" {
		t.Fatalf("document fields = %#v, want id=u1 and name=Ada", doc.Fields)
	}
}

func assertFirestoreDocumentThroughSDK(t *testing.T, h http.Handler) {
	t.Helper()

	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)

	client, err := gcpfirestore.NewRESTClient(t.Context(), seedFirestoreProject,
		option.WithEndpoint(ts.URL),
		option.WithoutAuthentication(),
		option.WithHTTPClient(ts.Client()),
	)
	if err != nil {
		t.Fatalf("NewRESTClient: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	snap, err := client.Collection("users").Doc("u1").Get(t.Context())
	if err != nil {
		t.Fatalf("Firestore SDK Get: %v", err)
	}
	wantPath := "projects/" + seedFirestoreProject + "/databases/(default)/documents/users/u1"
	if snap.Ref.ID != "u1" || snap.Ref.Path != wantPath {
		t.Fatalf("Firestore SDK document ref = %q (%s), want %s", snap.Ref.Path, snap.Ref.ID, wantPath)
	}

	got := snap.Data()
	if got["id"] != "u1" || got["name"] != "Ada" {
		t.Fatalf("Firestore SDK document fields = %#v, want id=u1 and name=Ada", got)
	}
}

func TestGCPFirestoreFixtureIsReadableThroughREST(t *testing.T) {
	app := seedFirestoreApp(t, "")
	h := app.handlerFor(app.backends[providerGCP], app.seedFor(providerGCP))

	rec := adminDo(h, http.MethodPost, "/_cloudemu/seed", "", seedFirestoreFixture)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /_cloudemu/seed = %d %s", rec.Code, rec.Body.String())
	}

	assertFirestoreDocumentThroughSDK(t, h)

	docs := "/v1/projects/" + seedFirestoreProject + "/databases/(default)/documents/users"
	assertFirestoreDocument(t, h, docs+"/u1")

	rec = adminDo(h, http.MethodGet, docs+"?pageSize=10", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("LIST %s = %d %s", docs, rec.Code, rec.Body.String())
	}

	var list seedFirestoreListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode LIST %s: %v", docs, err)
	}
	if len(list.Documents) != 1 || list.Documents[0].Fields["name"].StringValue != "Ada" {
		t.Fatalf("LIST %s documents = %#v", docs, list.Documents)
	}

	query := `{"structuredQuery":{"from":[{"collectionId":"users"}]}}`
	queryPath := "/v1/projects/" + seedFirestoreProject + "/databases/(default)/documents:runQuery"
	rec = adminDo(h, http.MethodPost, queryPath, "", query)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST %s = %d %s", queryPath, rec.Code, rec.Body.String())
	}

	var results []seedFirestoreQueryResult
	if err := json.Unmarshal(rec.Body.Bytes(), &results); err != nil {
		t.Fatalf("decode POST %s: %v", queryPath, err)
	}
	if len(results) != 1 || results[0].Document == nil ||
		results[0].Document.Fields["name"].StringValue != "Ada" {
		t.Fatalf("POST %s results = %#v", queryPath, results)
	}
}

func TestGCPFirestoreInitDirFixtureIsReadableThroughREST(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "firestore.json"), []byte(seedFirestoreFixture), 0o600); err != nil {
		t.Fatal(err)
	}

	app := seedFirestoreApp(t, dir)
	h := app.handlerFor(app.backends[providerGCP], app.seedFor(providerGCP))
	assertFirestoreDocumentThroughSDK(t, h)
	docs := "/v1/projects/" + seedFirestoreProject + "/databases/(default)/documents/users"
	assertFirestoreDocument(t, h, docs+"/u1")
}
