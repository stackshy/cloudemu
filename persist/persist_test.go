package persist_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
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

	ps, err := persisttest.Save(ctx, snapServices(t, src), persist.Options{IncludeBodies: true})
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	dst := cloudemu.NewAWS()
	if err := persisttest.Load(ctx, snapServices(t, dst), ps); err != nil {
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

// TestExportAllRestoreAllMultiProvider: one bundle holds every provider, and a restore
// puts each back into the matching target.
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

	snap, err := persisttest.Export(ctx, map[string]persist.Services{
		"aws": snapServices(t, aws),
		"gcp": snapServices(t, gcp),
	}, persist.Options{IncludeBodies: true})
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	aws2, gcp2 := cloudemu.NewAWS(), cloudemu.NewGCP()
	dst := map[string]persist.Services{
		"aws": snapServices(t, aws2),
		"gcp": snapServices(t, gcp2),
	}
	if err := persisttest.Restore(ctx, snap, dst); err != nil {
		t.Fatalf("restore: %v", err)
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
// records object keys/metadata but drops the bytes, and that IncludeBodies keeps
// them. This is the flag that keeps the snapshot file KB-sized by default. With the AWS
// S3 mock now snapshotting itself, the guarantee is asserted through a restore:
// metadata-only keeps the object but empties its bytes, while IncludeBodies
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
	meta, err := persisttest.Save(ctx, snapServices(t, src), persist.Options{IncludeBodies: false})
	if err != nil {
		t.Fatalf("export metadata-only: %v", err)
	}

	metaDst := cloudemu.NewAWS()
	if err := persisttest.Load(ctx, snapServices(t, metaDst), meta); err != nil {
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

	// IncludeBodies: the bytes survive.
	full, err := persisttest.Save(ctx, snapServices(t, src), persist.Options{IncludeBodies: true})
	if err != nil {
		t.Fatalf("export with assets: %v", err)
	}

	fullDst := cloudemu.NewAWS()
	if err := persisttest.Load(ctx, snapServices(t, fullDst), full); err != nil {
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

// TestRestoreEmptyIsNoError confirms an empty snapshot restores cleanly.
func TestRestoreEmptyIsNoError(t *testing.T) {
	ctx := context.Background()
	dst := cloudemu.NewAWS()
	if err := persist.Apply(ctx, &persist.Capture{}, map[string]persist.Services{"aws": snapServices(t, dst)}, nil); err != nil {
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

	ps, err := persisttest.Save(ctx, snapServices(t, src), persist.Options{})
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	dst := cloudemu.NewAWS()
	if err := persisttest.Load(ctx, snapServices(t, dst), ps); err != nil {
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

// TestReadRejectsSchema5: a file the last schema 5 build saved does not read as
// a bundle.
func TestReadRejectsSchema5(t *testing.T) {
	f, err := os.Open(filepath.Join("..", "cmd", "cloudemu", "testdata", "state_schema5.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	_, err = persist.ReadBundle(f)
	if !errors.Is(err, persist.ErrOlderBuild) {
		t.Fatalf("ReadBundle(schema 5) = %v, want ErrOlderBuild", err)
	}

	if want := "written by an older build (schema 5); this build reads format 8"; err.Error() != want {
		t.Fatalf("ReadBundle(schema 5) error = %q, want %q", err, want)
	}
}
