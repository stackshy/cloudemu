package bigquery_test

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	bq "google.golang.org/api/bigquery/v2"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/features/recorder"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

const sdkProject = "demo-project"

// newSDK builds the real google.golang.org/api/bigquery/v2 discovery client
// pointed at an in-process GCP server. The endpoint keeps the /bigquery/v2/
// path segment (the client appends projects/... to its BasePath), which the
// handler's Matches gate requires.
func newSDK(t *testing.T, interceptors ...config.Interceptor) *bq.Service {
	t.Helper()

	cloud := cloudemu.NewGCP(config.WithClock(testClock()), config.WithGCPProjects(sdkProject),
		config.WithInterceptors(interceptors...))
	srv := gcpserver.New(gcpserver.Drivers{BigQuery: cloud.BigQuery})
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	svc, err := bq.NewService(context.Background(),
		option.WithEndpoint(ts.URL+"/bigquery/v2/"),
		option.WithoutAuthentication(),
	)
	if err != nil {
		t.Fatalf("bigquery.NewService: %v", err)
	}

	return svc
}

// TestSDKDatasetLifecycle drives the dataset surface through the real client:
// insert -> get (id/etag/location/labels round-trip) -> list -> patch (merge)
// -> update (replace) -> delete.
func TestSDKDatasetLifecycle(t *testing.T) {
	svc := newSDK(t)
	ctx := context.Background()

	created, err := svc.Datasets.Insert(sdkProject, &bq.Dataset{
		DatasetReference: &bq.DatasetReference{DatasetId: "ds_sdk"},
		FriendlyName:     "Friendly",
		Labels:           map[string]string{"env": "test"},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Datasets.Insert: %v", err)
	}

	if created.Id != sdkProject+":ds_sdk" {
		t.Fatalf("dataset id = %q, want %s:ds_sdk", created.Id, sdkProject)
	}

	if created.Location != "US" {
		t.Fatalf("location = %q, want US", created.Location)
	}

	if created.Etag == "" || created.CreationTime == 0 {
		t.Fatalf("etag/creationTime not populated: %+v", created)
	}

	got, err := svc.Datasets.Get(sdkProject, "ds_sdk").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Datasets.Get: %v", err)
	}

	if got.Labels["env"] != "test" || got.FriendlyName != "Friendly" {
		t.Fatalf("dataset did not round-trip: %+v", got)
	}

	list, err := svc.Datasets.List(sdkProject).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Datasets.List: %v", err)
	}

	if len(list.Datasets) != 1 || list.Datasets[0].Id != sdkProject+":ds_sdk" {
		t.Fatalf("list = %+v", list.Datasets)
	}

	// PATCH merges labels; existing env stays, team added.
	patched, err := svc.Datasets.Patch(sdkProject, "ds_sdk", &bq.Dataset{
		Labels: map[string]string{"team": "data"},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Datasets.Patch: %v", err)
	}

	if patched.Labels["env"] != "test" || patched.Labels["team"] != "data" {
		t.Fatalf("patch did not merge labels: %+v", patched.Labels)
	}

	if err := svc.Datasets.Delete(sdkProject, "ds_sdk").Context(ctx).Do(); err != nil {
		t.Fatalf("Datasets.Delete: %v", err)
	}

	if _, err := svc.Datasets.Get(sdkProject, "ds_sdk").Context(ctx).Do(); err == nil {
		t.Fatal("dataset still present after delete")
	}
}

// TestSDKTableSchemaLifecycle drives the table surface through the real client,
// asserting the colon+dot id, the schema round-trip (mode NULLABLE echo on a
// field sent without a mode, a REQUIRED field, and a nested RECORD), then a
// schema update (add a column).
func TestSDKTableSchemaLifecycle(t *testing.T) {
	svc := newSDK(t)
	ctx := context.Background()

	if _, err := svc.Datasets.Insert(sdkProject, &bq.Dataset{
		DatasetReference: &bq.DatasetReference{DatasetId: "ds_tbl"},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("Datasets.Insert: %v", err)
	}

	schema := &bq.TableSchema{Fields: []*bq.TableFieldSchema{
		{Name: "id", Type: "INTEGER", Mode: "REQUIRED"},
		{Name: "name", Type: "STRING"}, // no mode -> must echo NULLABLE
		{Name: "addr", Type: "RECORD", Fields: []*bq.TableFieldSchema{
			{Name: "city", Type: "STRING"},
			{Name: "zip", Type: "STRING", Mode: "REQUIRED"},
		}},
	}}

	created, err := svc.Tables.Insert(sdkProject, "ds_tbl", &bq.Table{
		TableReference: &bq.TableReference{ProjectId: sdkProject, DatasetId: "ds_tbl", TableId: "t_sdk"},
		Schema:         schema,
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Tables.Insert: %v", err)
	}

	if created.Id != sdkProject+":ds_tbl.t_sdk" {
		t.Fatalf("table id = %q, want %s:ds_tbl.t_sdk", created.Id, sdkProject)
	}

	if created.Type != "TABLE" {
		t.Fatalf("type = %q, want TABLE", created.Type)
	}

	got, err := svc.Tables.Get(sdkProject, "ds_tbl", "t_sdk").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Tables.Get: %v", err)
	}

	assertSchemaRoundTrip(t, got.Schema)

	// Update: replace the schema with an added column. The client's UPDATE (PUT)
	// carries the full table.
	got.Schema.Fields = append(got.Schema.Fields, &bq.TableFieldSchema{Name: "created", Type: "TIMESTAMP"})

	updated, err := svc.Tables.Update(sdkProject, "ds_tbl", "t_sdk", got).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Tables.Update: %v", err)
	}

	if len(updated.Schema.Fields) != 4 || updated.Schema.Fields[3].Name != "created" {
		t.Fatalf("schema update did not add column: %+v", updated.Schema.Fields)
	}

	if err := svc.Tables.Delete(sdkProject, "ds_tbl", "t_sdk").Context(ctx).Do(); err != nil {
		t.Fatalf("Tables.Delete: %v", err)
	}
}

func assertSchemaRoundTrip(t *testing.T, schema *bq.TableSchema) {
	t.Helper()

	if schema == nil || len(schema.Fields) != 3 {
		t.Fatalf("schema not round-tripped: %+v", schema)
	}

	if schema.Fields[0].Mode != "REQUIRED" {
		t.Fatalf("REQUIRED field mode lost: %+v", schema.Fields[0])
	}

	// A field sent without a mode must read back NULLABLE.
	if schema.Fields[1].Name != "name" || schema.Fields[1].Mode != "NULLABLE" {
		t.Fatalf("default mode not echoed NULLABLE: %+v", schema.Fields[1])
	}

	rec := schema.Fields[2]
	if rec.Type != "RECORD" || len(rec.Fields) != 2 {
		t.Fatalf("nested RECORD lost: %+v", rec)
	}

	if rec.Fields[0].Mode != "NULLABLE" || rec.Fields[1].Mode != "REQUIRED" {
		t.Fatalf("nested field modes lost: %+v", rec.Fields)
	}
}

func TestSDKGetOperationNames(t *testing.T) {
	rec, inj := recorder.New(testClock()), inject.NewInjector()
	svc := newSDK(t, rec, inj)

	for _, tc := range []struct {
		op, view string
	}{
		{"GetDataset", ""}, {"GetDataset", "ACL"},
		{"GetTable", ""}, {"GetTable", "BASIC"},
	} {
		t.Run(tc.op+"/"+tc.view, func(t *testing.T) {
			rec.Reset()
			inj.Set(inject.Rule{Service: "bigquery", Operation: tc.op},
				cerrors.New(cerrors.Unavailable, "injected"), inject.NewCountdown(1))

			var err error
			if tc.op == "GetDataset" {
				call := svc.Datasets.Get(sdkProject, "ds")
				if tc.view != "" {
					call.DatasetView(tc.view)
				}

				_, err = call.Do()
			} else {
				call := svc.Tables.Get(sdkProject, "ds", "t")
				if tc.view != "" {
					call.View(tc.view)
				}

				_, err = call.Do()
			}

			var apiErr *googleapi.Error
			if !errors.As(err, &apiErr) || apiErr.Code != http.StatusServiceUnavailable || apiErr.Message != "injected" {
				t.Fatalf("GET error = %v, want injected 503", err)
			}

			if calls := rec.CallsFor("bigquery", tc.op); len(calls) != 1 {
				t.Fatalf("recorded %d %s calls, want one", len(calls), tc.op)
			}
		})
	}
}

func TestSDKDatasetACLView(t *testing.T) {
	svc := newSDK(t)
	full, err := svc.Datasets.Insert(sdkProject, &bq.Dataset{
		DatasetReference: &bq.DatasetReference{DatasetId: "ds"},
		Description:      "metadata",
	}).Do()
	if err != nil {
		t.Fatal(err)
	}

	acl, err := svc.Datasets.Get(sdkProject, "ds").DatasetView("ACL").Do()
	if err != nil {
		t.Fatal(err)
	}

	if acl.CreationTime == 0 || acl.CreationTime != full.CreationTime ||
		acl.LastModifiedTime == 0 || acl.LastModifiedTime != full.LastModifiedTime ||
		len(acl.Access) == 0 || acl.Description != "" {
		t.Fatalf("unexpected ACL projection: %+v", acl)
	}
}

func TestSDKInvalidTableDefaultsAndSchema(t *testing.T) {
	svc := newSDK(t)
	_, err := svc.Datasets.Insert(sdkProject, &bq.Dataset{
		DatasetReference:         &bq.DatasetReference{DatasetId: "ds"},
		DefaultTableExpirationMs: math.MaxInt64,
	}).Do()
	if err != nil {
		t.Fatal(err)
	}

	for field, table := range map[string]*bq.Table{
		"defaultTableExpirationMs": {},
		"FOREIGN": {
			ExpirationTime: math.MaxInt64,
			Schema:         &bq.TableSchema{Fields: []*bq.TableFieldSchema{{Name: "external", Type: "FOREIGN"}}},
		},
	} {
		table.TableReference = &bq.TableReference{DatasetId: "ds", TableId: "t"}
		_, err := svc.Tables.Insert(sdkProject, "ds", table).Do()

		var apiErr *googleapi.Error
		if !errors.As(err, &apiErr) || apiErr.Code != http.StatusBadRequest || !strings.Contains(apiErr.Message, field) {
			t.Errorf("insert = %v, want 400 mentioning %s", err, field)
		}
	}
}

func TestSDKClearLabels(t *testing.T) {
	svc := newSDK(t)
	labels := map[string]string{"team": "data", "env": "test"}
	ds, err := svc.Datasets.Insert(sdkProject, &bq.Dataset{
		DatasetReference: &bq.DatasetReference{DatasetId: "ds"}, Labels: labels,
	}).Do()
	if err != nil {
		t.Fatal(err)
	}

	tbl, err := svc.Tables.Insert(sdkProject, "ds", &bq.Table{
		TableReference: &bq.TableReference{DatasetId: "ds", TableId: "t"}, Labels: labels,
	}).Do()
	if err != nil {
		t.Fatal(err)
	}

	if len(ds.Labels) != 2 || len(tbl.Labels) != 2 {
		t.Fatalf("initial labels = %v, %v", ds.Labels, tbl.Labels)
	}

	if _, err := svc.Datasets.Patch(sdkProject, "ds", &bq.Dataset{NullFields: []string{"Labels"}}).Do(); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Tables.Patch(sdkProject, "ds", "t", &bq.Table{NullFields: []string{"Labels"}}).Do(); err != nil {
		t.Fatal(err)
	}

	ds, err = svc.Datasets.Get(sdkProject, "ds").Do()
	if err != nil {
		t.Fatal(err)
	}

	tbl, err = svc.Tables.Get(sdkProject, "ds", "t").Do()
	if err != nil {
		t.Fatal(err)
	}

	if len(ds.Labels) != 0 || len(tbl.Labels) != 0 {
		t.Fatalf("labels after clear = %v, %v", ds.Labels, tbl.Labels)
	}
}

func TestSDKListDatasets(t *testing.T) {
	svc := newSDK(t)
	for id, team := range map[string]string{"a": "data", "b": "ops", "c": "data", "_hidden": "data"} {
		_, err := svc.Datasets.Insert(sdkProject, &bq.Dataset{
			DatasetReference: &bq.DatasetReference{DatasetId: id}, Labels: map[string]string{"team": team},
		}).Do()
		if err != nil {
			t.Fatal(err)
		}
	}

	const filter = "labels.team:data"
	var token string
	for _, id := range []string{"a", "c"} {
		page, err := svc.Datasets.List(sdkProject).Filter(filter).MaxResults(1).PageToken(token).Do()
		if err != nil {
			t.Fatal(err)
		}

		if len(page.Datasets) != 1 || page.Datasets[0].Id != sdkProject+":"+id {
			t.Fatalf("filtered page = %+v, want only %s", page.Datasets, id)
		}

		token = page.NextPageToken
		if (token == "") != (id == "c") {
			t.Fatalf("unexpected token %q after %s", token, id)
		}
	}

	all, err := svc.Datasets.List(sdkProject).Filter(filter).All(true).Do()
	if err != nil {
		t.Fatal(err)
	}

	var ids []string
	for _, ds := range all.Datasets {
		ids = append(ids, ds.Id)
	}

	wantIDs(t, ids, sdkProject+":_hidden", sdkProject+":a", sdkProject+":c")
}

func TestSDKListTables(t *testing.T) {
	svc := newSDK(t)
	_, err := svc.Datasets.Insert(sdkProject, &bq.Dataset{DatasetReference: &bq.DatasetReference{DatasetId: "ds"}}).Do()
	if err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{"b", "a"} {
		_, err := svc.Tables.Insert(sdkProject, "ds", &bq.Table{
			TableReference: &bq.TableReference{DatasetId: "ds", TableId: id},
		}).Do()
		if err != nil {
			t.Fatal(err)
		}
	}

	var token string
	for _, id := range []string{"a", "b"} {
		page, err := svc.Tables.List(sdkProject, "ds").MaxResults(1).PageToken(token).Do()
		if err != nil {
			t.Fatal(err)
		}

		if page.TotalItems != 2 || len(page.Tables) != 1 || page.Tables[0].Id != sdkProject+":ds."+id {
			t.Fatalf("page = %+v, want only %s and totalItems 2", page, id)
		}

		token = page.NextPageToken
		if (token == "") != (id == "b") {
			t.Fatalf("unexpected token %q after %s", token, id)
		}
	}
}
