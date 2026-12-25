package persist_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/seed"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// TestExportRestoreRoundTrip is the core persistence guarantee: state exported
// from one provider, serialized to JSON, and restored into a fresh provider is
// intact: buckets/objects and tables/items survive a stop-start cycle.
func TestExportRestoreRoundTrip(t *testing.T) {
	ctx := context.Background()

	src := cloudemu.NewAWS()
	tSrc := seed.Target{Storage: src.S3, Database: src.DynamoDB, Secrets: src.SecretsManager, Compute: src.EC2}

	if err := seed.Apply(ctx, seed.Fixtures{
		Buckets: []seed.Bucket{{
			Name:    "app-data",
			Objects: []seed.Object{{Key: "config.yaml", Body: "port: 8080", ContentType: "text/yaml"}},
		}},
		Tables: []seed.Table{{
			Name:         "users",
			PartitionKey: "id",
			Items:        []map[string]any{{"id": "u1", "name": "Ada"}},
		}},
		Secrets: []seed.Secret{{Name: "db-password", Value: "s3cr3t", Description: "prod db"}},
		Instances: []seed.Instance{{
			ImageID: "ami-123", InstanceType: "t3.micro", Count: 2, Name: "web",
		}},
	}, tSrc); err != nil {
		t.Fatalf("seed source: %v", err)
	}

	ps, err := persist.Export(ctx, snapServices(t, src), persist.Options{IncludeAssets: true})
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	// Round-trip through JSON exactly as the on-disk snapshot would.
	raw, err := json.Marshal(ps)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var restored persist.ProviderState
	if err := json.Unmarshal(raw, &restored); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	dst := cloudemu.NewAWS()
	if err := persist.Restore(ctx, snapServices(t, dst), &restored); err != nil {
		t.Fatalf("restore: %v", err)
	}

	obj, err := dst.S3.GetObject(ctx, "app-data", "config.yaml")
	if err != nil {
		t.Fatalf("get restored object: %v", err)
	}
	if string(obj.Data) != "port: 8080" {
		t.Fatalf("restored object body = %q, want %q", obj.Data, "port: 8080")
	}
	if obj.Info.ContentType != "text/yaml" {
		t.Fatalf("restored content-type = %q, want text/yaml", obj.Info.ContentType)
	}

	res, err := dst.DynamoDB.Scan(ctx, dbdriver.ScanInput{Table: "users"})
	if err != nil {
		t.Fatalf("scan restored table: %v", err)
	}
	if len(res.Items) != 1 || res.Items[0]["name"] != "Ada" {
		t.Fatalf("restored items = %v, want one item {id:u1,name:Ada}", res.Items)
	}

	sv, err := dst.SecretsManager.GetSecretValue(ctx, "db-password", "")
	if err != nil {
		t.Fatalf("get restored secret: %v", err)
	}
	if string(sv.Value) != "s3cr3t" {
		t.Fatalf("restored secret value = %q, want s3cr3t", sv.Value)
	}

	insts, err := dst.EC2.DescribeInstances(ctx, nil, nil)
	if err != nil {
		t.Fatalf("describe restored instances: %v", err)
	}
	if len(insts) != 2 {
		t.Fatalf("restored instance count = %d, want 2", len(insts))
	}
	if insts[0].ImageID != "ami-123" || insts[0].Tags["Name"] != "web" {
		t.Fatalf("restored instance = %+v, want ami-123 / Name=web", insts[0])
	}
}

// TestExportAllRestoreAllMultiProvider covers the whole-emulator core used by
// both the persist-on-stop path and the snapshot admin endpoint: ExportAll
// captures every provider into one Snapshot, and RestoreAll puts each back into
// the matching target.
func TestExportAllRestoreAllMultiProvider(t *testing.T) {
	ctx := context.Background()

	aws, gcp := cloudemu.NewAWS(), cloudemu.NewGCP()
	src := map[string]seed.Target{
		"aws": {Storage: aws.S3, Database: aws.DynamoDB},
		"gcp": {Storage: gcp.GCS, Database: gcp.Firestore},
	}
	if err := seed.Apply(ctx, seed.Fixtures{Buckets: []seed.Bucket{{Name: "a", Objects: []seed.Object{{Key: "k", Body: "av"}}}}}, src["aws"]); err != nil {
		t.Fatalf("seed aws: %v", err)
	}
	if err := seed.Apply(ctx, seed.Fixtures{Buckets: []seed.Bucket{{Name: "gcs-bucket", Objects: []seed.Object{{Key: "k", Body: "gv"}}}}}, src["gcp"]); err != nil {
		t.Fatalf("seed gcp: %v", err)
	}

	snap, err := persist.ExportAll(ctx, map[string]persist.Services{
		"aws": snapServices(t, aws),
		"gcp": snapServices(t, gcp),
	}, persist.Options{IncludeAssets: true})
	if err != nil {
		t.Fatalf("ExportAll: %v", err)
	}
	if snap.FormatVersion != persist.FormatVersion || len(snap.Providers) != 2 {
		t.Fatalf("ExportAll snapshot = %+v", snap)
	}

	raw, _ := json.Marshal(snap)
	var got persist.Snapshot
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	aws2, gcp2 := cloudemu.NewAWS(), cloudemu.NewGCP()
	dst := map[string]persist.Services{
		"aws": snapServices(t, aws2),
		"gcp": snapServices(t, gcp2),
	}
	if err := persist.RestoreAll(ctx, &got, dst); err != nil {
		t.Fatalf("RestoreAll: %v", err)
	}

	ao, err := aws2.S3.GetObject(ctx, "a", "k")
	if err != nil || string(ao.Data) != "av" {
		t.Fatalf("aws restore = %v / %q", err, dataOf(ao))
	}
	go_, err := gcp2.GCS.GetObject(ctx, "gcs-bucket", "k")
	if err != nil || string(go_.Data) != "gv" {
		t.Fatalf("gcp restore = %v / %q", err, dataOf(go_))
	}
}

func dataOf(o *storagedriver.Object) []byte {
	if o == nil {
		return nil
	}

	return o.Data
}

// TestExportMetadataOnlyOmitsBodies verifies the default (metadata-only) export
// records object keys/metadata but drops the bytes, and that IncludeAssets keeps
// them. This is the flag that keeps the snapshot file KB-sized by default. With the AWS
// S3 mock now snapshotting itself, the guarantee is asserted through a restore:
// metadata-only keeps the object but empties its bytes, while IncludeAssets
// keeps them.
func TestExportMetadataOnlyOmitsBodies(t *testing.T) {
	ctx := context.Background()

	src := cloudemu.NewAWS()
	tSrc := seed.Target{Storage: src.S3}
	if err := seed.Apply(ctx, seed.Fixtures{
		Buckets: []seed.Bucket{{Name: "b", Objects: []seed.Object{{Key: "k", Body: "secret-bytes"}}}},
	}, tSrc); err != nil {
		t.Fatalf("seed source: %v", err)
	}

	// Metadata-only: the object is restored (still listed) but its bytes are gone.
	meta, err := persist.Export(ctx, snapServices(t, src), persist.Options{IncludeAssets: false})
	if err != nil {
		t.Fatalf("export metadata-only: %v", err)
	}

	metaDst := cloudemu.NewAWS()
	if err := persist.Restore(ctx, snapServices(t, metaDst), &meta); err != nil {
		t.Fatalf("restore metadata-only: %v", err)
	}

	head, err := metaDst.S3.HeadObject(ctx, "b", "k")
	if err != nil {
		t.Fatalf("metadata-only dropped object metadata: %v", err)
	}
	if head.Key != "k" {
		t.Fatalf("restored object key = %q, want k", head.Key)
	}

	mo, err := metaDst.S3.GetObject(ctx, "b", "k")
	if err != nil {
		t.Fatalf("get metadata-only object: %v", err)
	}
	if len(mo.Data) != 0 {
		t.Fatalf("metadata-only kept body: %q", mo.Data)
	}

	// IncludeAssets: the bytes survive.
	full, err := persist.Export(ctx, snapServices(t, src), persist.Options{IncludeAssets: true})
	if err != nil {
		t.Fatalf("export with assets: %v", err)
	}

	fullDst := cloudemu.NewAWS()
	if err := persist.Restore(ctx, snapServices(t, fullDst), &full); err != nil {
		t.Fatalf("restore with assets: %v", err)
	}

	fo, err := fullDst.S3.GetObject(ctx, "b", "k")
	if err != nil {
		t.Fatalf("get asset object: %v", err)
	}
	if string(fo.Data) != "secret-bytes" {
		t.Fatalf("asset export dropped body: %q", fo.Data)
	}
}

// TestRestoreEmptyIsNoError confirms an empty/zero snapshot restores cleanly:
// a missing state file (first ever start) must not error.
func TestRestoreEmptyIsNoError(t *testing.T) {
	ctx := context.Background()
	dst := cloudemu.NewAWS()
	if err := persist.Restore(ctx, snapServices(t, dst), &persist.ProviderState{}); err != nil {
		t.Fatalf("restore empty: %v", err)
	}
}

// TestExportRestorePreservesGSIs covers L2: a table's secondary indexes must
// survive snapshot/restore, or a Query against a GSI breaks after a restart.
func TestExportRestorePreservesGSIs(t *testing.T) {
	ctx := context.Background()

	src := cloudemu.NewAWS()
	if err := src.DynamoDB.CreateTable(ctx, dbdriver.TableConfig{
		Name:         "orders",
		PartitionKey: "id",
		GSIs:         []dbdriver.GSIConfig{{Name: "by-customer", PartitionKey: "customerId"}},
	}); err != nil {
		t.Fatalf("create table with GSI: %v", err)
	}

	ps, err := persist.Export(ctx, snapServices(t, src), persist.Options{})
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	dst := cloudemu.NewAWS()
	if err := persist.Restore(ctx, snapServices(t, dst), &ps); err != nil {
		t.Fatalf("restore: %v", err)
	}

	idxs, err := dst.DynamoDB.ListIndexes(ctx, "orders")
	if err != nil {
		t.Fatalf("list indexes: %v", err)
	}
	if len(idxs) != 1 || idxs[0].Name != "by-customer" || idxs[0].PartitionKey != "customerId" {
		t.Fatalf("GSI not restored: %+v", idxs)
	}
}

// TestSnapshotFileRoundTrip covers the on-disk layer: WriteFile then ReadFile
// preserves content, and an unknown format version is rejected rather than
// silently mis-restored.
func TestSnapshotFileRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "snapshot.json")

	snap := persist.Snapshot{
		Format:        persist.Format,
		FormatVersion: persist.FormatVersion,
		Providers: map[string]persist.ProviderState{
			"aws": {Services: map[string]json.RawMessage{"secretsmanager": json.RawMessage(`{"k":"v"}`)}},
		},
	}
	if err := snap.WriteFile(path); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	got, err := persist.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if got.FormatVersion != persist.FormatVersion || len(got.Providers["aws"].Services) != 1 {
		t.Fatalf("round-trip mismatch: %+v", got)
	}

	// A snapshot of a future/unknown format version must be rejected, not mis-parsed.
	bad := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(bad, []byte(`{"format":"cloudemu-snapshot","formatVersion":999}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := persist.ReadFile(bad); !errors.Is(err, persist.ErrFormat) {
		t.Fatalf("ReadFile(unknown format version) = %v, want ErrFormat", err)
	}
}

// TestReadRejectsSchema5: a file the last schema 5 build saved fails to read
// with an error that names the file, and the file is not changed.
func TestReadRejectsSchema5(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join("..", "cmd", "cloudemu", "testdata", "state_schema5.json"))
	if err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, fixture, 0o600); err != nil {
		t.Fatal(err)
	}

	_, err = persist.ReadFile(path)
	if !errors.Is(err, persist.ErrOlderBuild) {
		t.Fatalf("ReadFile(schema 5) = %v, want ErrOlderBuild", err)
	}

	want := "state file " + path + ": written by an older build (schema 5); this build reads format 6; the file was not changed"
	if err.Error() != want {
		t.Fatalf("ReadFile(schema 5) error = %q, want %q", err, want)
	}

	if got, _ := os.ReadFile(path); !bytes.Equal(got, fixture) {
		t.Fatal("ReadFile changed the file")
	}
}

// TestWriteFileFreshNestedDirAndOverwrite exercises the durable-write path: a
// write into a fresh multi-level directory (MkdirAll + file fsync + parent-dir
// fsync) succeeds and round-trips, and a second write atomically replaces the
// existing target rather than failing on the rename.
func TestWriteFileFreshNestedDirAndOverwrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a", "b", "c", "snapshot.json")

	snap := persist.Snapshot{
		Format:        persist.Format,
		FormatVersion: persist.FormatVersion,
		Providers: map[string]persist.ProviderState{
			"aws": {Services: map[string]json.RawMessage{"s3": json.RawMessage(`{"one":1}`)}},
		},
	}
	if err := snap.WriteFile(path); err != nil {
		t.Fatalf("WriteFile (fresh nested dir): %v", err)
	}

	got, err := persist.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if len(got.Providers["aws"].Services) != 1 {
		t.Fatalf("round-trip mismatch: %+v", got)
	}

	// Overwrite the existing target: the rename must replace it atomically.
	snap2 := persist.Snapshot{
		Format:        persist.Format,
		FormatVersion: persist.FormatVersion,
		Providers: map[string]persist.ProviderState{
			"aws": {Services: map[string]json.RawMessage{"s3": json.RawMessage(`{"one":1}`), "ec2": json.RawMessage(`{"two":2}`)}},
		},
	}
	if err := snap2.WriteFile(path); err != nil {
		t.Fatalf("WriteFile (overwrite existing): %v", err)
	}

	got2, err := persist.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile after overwrite: %v", err)
	}
	if len(got2.Providers["aws"].Services) != 2 {
		t.Fatalf("overwrite not reflected: %+v", got2)
	}
}

// TestReadFileErrorNamesFile: whatever is wrong with a state file, the error
// says which file, so serve's refusal to start points at it.
func TestReadFileErrorNamesFile(t *testing.T) {
	dir := t.TempDir()

	cases := map[string]func(path string) error{
		"missing":    func(string) error { return nil },
		"directory":  func(path string) error { return os.Mkdir(path, 0o700) },
		"not json":   func(path string) error { return os.WriteFile(path, []byte("{ not json"), 0o600) },
		"truncated":  func(path string) error { return os.WriteFile(path, []byte(`{"schemaVersion": 5, "provi`), 0o600) },
		"empty":      func(path string) error { return os.WriteFile(path, nil, 0o600) },
		"old schema": func(path string) error { return os.WriteFile(path, []byte(`{"schemaVersion": 4}`), 0o600) },
		"new schema": func(path string) error { return os.WriteFile(path, []byte(`{"schemaVersion": 99}`), 0o600) },
	}

	for name, write := range cases {
		path := filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+".json")
		if err := write(path); err != nil {
			t.Fatal(err)
		}

		_, err := persist.ReadFile(path)
		if err == nil || !strings.Contains(err.Error(), path) {
			t.Errorf("%s: ReadFile error = %v, want one naming %s", name, err, path)
		}
	}
}
