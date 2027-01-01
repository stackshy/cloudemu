package seed_test

import (
	"context"
	"embed"
	"errors"
	"io"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	ddbtypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/seed"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

//go:embed testdata/fixtures.json
var fixturesFS embed.FS

// TestSeedAWSReadViaSDK is the #250 acceptance: embed a fixtures dir, seed the
// AWS drivers, and read the resources back through real SDK clients.
func TestSeedAWSReadViaSDK(t *testing.T) {
	ctx := context.Background()

	f, err := seed.LoadFS(fixturesFS, "testdata/fixtures.json")
	if err != nil {
		t.Fatalf("LoadFS: %v", err)
	}

	cloud := cloudemu.NewAWS()
	if err := seed.Apply(ctx, f, seed.Target{
		Storage:  cloud.S3,
		Database: cloud.DynamoDB,
		Secrets:  cloud.SecretsManager,
		Compute:  cloud.EC2,
	}); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{S3: cloud.S3, DynamoDB: cloud.DynamoDB}))
	t.Cleanup(ts.Close)

	cfg := sdkconfig.AWS("", "us-east-1", "t", "t", "")

	// Object storage: the seeded object comes back through the real S3 client.
	s3c := s3.NewFromConfig(cfg, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(ts.URL)
		o.UsePathStyle = true
	})
	obj, err := s3c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String("app-data"), Key: aws.String("config.yaml")})
	if err != nil {
		t.Fatalf("GetObject: %v", err)
	}
	body, _ := io.ReadAll(obj.Body)
	if string(body) != "port: 8080" {
		t.Fatalf("seeded object body = %q, want %q", body, "port: 8080")
	}

	// NoSQL: the seeded item comes back through the real DynamoDB client.
	ddb := dynamodb.NewFromConfig(cfg, func(o *dynamodb.Options) { o.BaseEndpoint = aws.String(ts.URL) })
	got, err := ddb.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String("users"),
		Key:       map[string]ddbtypes.AttributeValue{"id": &ddbtypes.AttributeValueMemberS{Value: "u1"}},
	})
	if err != nil {
		t.Fatalf("GetItem: %v", err)
	}
	name, ok := got.Item["name"].(*ddbtypes.AttributeValueMemberS)
	if !ok || name.Value != "Ada" {
		t.Fatalf("seeded item = %+v, want name=Ada", got.Item)
	}

	// Secrets and instances applied through their drivers.
	if _, err := cloud.SecretsManager.GetSecret(ctx, "db-password"); err != nil {
		t.Fatalf("seeded secret not found: %v", err)
	}
	insts, err := cloud.EC2.DescribeInstances(ctx, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(insts) != 2 {
		t.Fatalf("seeded instances = %d, want 2", len(insts))
	}
}

func TestLoadMalformed(t *testing.T) {
	if _, err := seed.Load([]byte(`{not json`)); err == nil {
		t.Fatal("Load of malformed JSON returned nil error")
	}
}

func TestLoadRejectsTrailingData(t *testing.T) {
	for _, input := range []string{`{} {}`, `{} junk`, `{}]`} {
		if _, err := seed.Load([]byte(input)); err == nil {
			t.Errorf("Load(%q) accepted trailing data", input)
		}
	}
}

func TestLoadAllowsCustomItemFields(t *testing.T) {
	input := `{"tables":[{"name":"users","partitionKey":"id","items":[{"id":"1","nickname":"Sam"}]}]}`
	f, err := seed.Load([]byte(input + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := f.Tables[0].Items[0]["nickname"]; got != "Sam" {
		t.Errorf("nickname = %v, want Sam", got)
	}
}

func TestLoadRejectsUnknownFields(t *testing.T) {
	for _, tc := range []struct {
		field string
		input string
	}{
		{"bucketz", `{"bucketz":[{"name":"demo"}]}`},
		{"objectz", `{"buckets":[{"name":"demo","objectz":[{"key":"a"}]}]}`},
	} {
		t.Run(tc.field, func(t *testing.T) {
			_, err := seed.Load([]byte(tc.input))
			if err == nil || !strings.Contains(err.Error(), tc.field) {
				t.Fatalf("Load error = %v, want an error naming %q", err, tc.field)
			}
		})
	}
}

// TestApplyValidationRejectsBeforeWriting is the important guard: an invalid
// fixture (here, a table with no partition key, whose items would otherwise
// silently collapse to one key) must be rejected, and nothing created.
func TestApplyValidationRejectsBeforeWriting(t *testing.T) {
	ctx := context.Background()
	cloud := cloudemu.NewAWS()
	target := seed.Target{Storage: cloud.S3, Database: cloud.DynamoDB}

	f := seed.Fixtures{
		Buckets: []seed.Bucket{{Name: "made-first"}},
		Tables:  []seed.Table{{Name: "no-pk" /* PartitionKey omitted */, Items: []map[string]any{{"a": 1}}}},
	}
	if err := seed.Apply(ctx, f, target); err == nil {
		t.Fatal("Apply accepted a table with no partitionKey")
	}
	// Validation runs before any writes, so the earlier bucket must NOT exist.
	buckets, err := cloud.S3.ListBuckets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(buckets) != 0 {
		t.Fatalf("a bucket was created despite the fixture being invalid (%d buckets) — validation should precede writes", len(buckets))
	}
}

func TestApplyNilDriver(t *testing.T) {
	ctx := context.Background()
	// Buckets declared but Storage is nil → clear error, not a panic.
	err := seed.Apply(ctx, seed.Fixtures{Buckets: []seed.Bucket{{Name: "b"}}}, seed.Target{})
	if err == nil {
		t.Fatal("Apply with buckets but nil Storage returned nil error")
	}
}

type recordingTableSeeder struct {
	dbdriver.Database

	tables         []seed.Table
	ignoreExisting []bool
}

func (s *recordingTableSeeder) SeedTable(
	_ context.Context, table seed.Table, ignoreExisting bool,
) error {
	s.tables = append(s.tables, table)
	s.ignoreExisting = append(s.ignoreExisting, ignoreExisting)

	return nil
}

func TestApplyDelegatesWholeTablesToTableSeeder(t *testing.T) {
	ctx := context.Background()
	database := &recordingTableSeeder{}
	tables := []seed.Table{
		{
			Name:         "users",
			PartitionKey: "id",
			Items:        []map[string]any{{"id": "u1"}},
		},
		{
			Name:         "events",
			PartitionKey: "id",
			SortKey:      "version",
			Items:        []map[string]any{{"id": "u1", "version": "v1"}},
		},
	}

	if err := seed.Apply(ctx, seed.Fixtures{Tables: tables}, seed.Target{Database: database},
		seed.IgnoreExisting()); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	if len(database.tables) != len(tables) {
		t.Fatalf("SeedTable calls = %d, want %d", len(database.tables), len(tables))
	}
	for i := range tables {
		if database.tables[i].Name != tables[i].Name ||
			database.tables[i].PartitionKey != tables[i].PartitionKey ||
			database.tables[i].SortKey != tables[i].SortKey ||
			len(database.tables[i].Items) != len(tables[i].Items) {
			t.Fatalf("SeedTable table %d = %#v, want %#v", i, database.tables[i], tables[i])
		}
		if !database.ignoreExisting[i] {
			t.Fatalf("SeedTable table %d did not receive ignoreExisting", i)
		}
	}
}

func TestResourceCount(t *testing.T) {
	f := seed.Fixtures{
		Buckets:   []seed.Bucket{{Name: "b", Objects: []seed.Object{{Key: "1"}, {Key: "2"}}}},          // 1 + 2
		Tables:    []seed.Table{{Name: "t", PartitionKey: "id", Items: []map[string]any{{"id": "x"}}}}, // 1 + 1
		Secrets:   []seed.Secret{{Name: "s"}},                                                          // 1
		Instances: []seed.Instance{{ImageID: "ami", Count: 3}},                                         // 3
	}
	if got := f.ResourceCount(); got != 9 {
		t.Fatalf("ResourceCount = %d, want 9", got)
	}
}

// deferringBuckets is a storage driver whose CreateBucket defers an effect.
type deferringBuckets struct {
	storagedriver.Bucket

	log []string
}

var errNoBucket = errors.New("no such bucket")

func (d *deferringBuckets) CreateBucket(ctx context.Context, name string) error {
	if name == "broken" {
		return errNoBucket
	}

	lifecycle.Defer(ctx, func(context.Context) { d.log = append(d.log, "effect "+name) })
	d.log = append(d.log, "create "+name)

	return nil
}

// TestApplyFlushes: effects the drivers defer run once, after the last write,
// also when a later write fails.
func TestApplyFlushes(t *testing.T) {
	for _, tc := range []struct {
		name    string
		buckets []string
		wantErr error
	}{
		{"all written", []string{"a", "b"}, nil},
		{"a write fails", []string{"a", "b", "broken"}, errNoBucket},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var f seed.Fixtures
			for _, b := range tc.buckets {
				f.Buckets = append(f.Buckets, seed.Bucket{Name: b})
			}

			d := &deferringBuckets{}
			if err := seed.Apply(context.Background(), f, seed.Target{Storage: d}); !errors.Is(err, tc.wantErr) {
				t.Fatalf("Apply = %v, want %v", err, tc.wantErr)
			}

			if want := []string{"create a", "create b", "effect a", "effect b"}; !slices.Equal(d.log, want) {
				t.Fatalf("order = %v, want %v", d.log, want)
			}
		})
	}
}
