package dynamodb

import (
	"context"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

func wantRefusal(t *testing.T, err error, code cerrors.Code, text string) {
	t.Helper()

	if cerrors.GetCode(err) != code || !strings.Contains(err.Error(), text) {
		t.Errorf("err = %v, want %v with %q", err, code, text)
	}
}

func TestValidateTable(t *testing.T) {
	good := func() *driver.TableRequest {
		return &driver.TableRequest{
			Table: driver.TableConfig{
				Name: "orders", PartitionKey: "id", ReadCapacityUnits: 1, WriteCapacityUnits: 1,
				Attributes: []driver.AttributeDef{{Name: "id", Type: "S"}},
			},
			KeyAttributes: []string{"id"},
		}
	}

	m := newTestMock()
	requireNoError(t, m.ValidateTable(context.Background(), good()))

	for text, edit := range map[string]func(*driver.TableRequest){
		"greater than or equal to 3":  func(r *driver.TableRequest) { r.Table.Name = "ab" },
		"less than or equal to 255":   func(r *driver.TableRequest) { r.Table.Name = strings.Repeat("a", 256) },
		"regular expression pattern":  func(r *driver.TableRequest) { r.Table.Name = "a b" },
		"Missing attributes: other":   func(r *driver.TableRequest) { r.KeyAttributes = []string{"id", "other"} },
		"does not exactly match":      func(r *driver.TableRequest) { r.KeyAttributes = nil },
		"must be specified when":      func(r *driver.TableRequest) { r.IndexThroughput = []driver.Throughput{{}} },
		"readCapacityUnits":           func(r *driver.TableRequest) { r.Table.ReadCapacityUnits = 0 },
		"writeCapacityUnits":          func(r *driver.TableRequest) { r.Table.WriteCapacityUnits = -1 },
		"Neither ReadCapacityUnits n": func(r *driver.TableRequest) { r.Table.BillingMode = billingPayPerRequest },
	} {
		req := good()
		edit(req)
		wantRefusal(t, m.ValidateTable(context.Background(), req), cerrors.InvalidArgument, text)
	}
}

func TestTableDefaults(t *testing.T) {
	m, ctx := newTestMock(), context.Background()
	mine := []driver.GSIConfig{{Name: "g", PartitionKey: "x"}}

	requireNoError(t, m.CreateTable(ctx, driver.TableConfig{
		Name: "t", PartitionKey: "pk", GSIs: mine, LSIs: []driver.LSIConfig{{Name: "l", SortKey: "y"}},
	}))
	assertEqual(t, "", mine[0].Projection)
	checkTableDefaults(t, m)

	backup, err := m.CreateBackup(ctx, "t", "b")
	requireNoError(t, err)

	assertEqual(t, billingProvisioned, backup.SourceTable.BillingMode)

	// The state keeps what the caller wrote, so older states restore unchanged.
	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	requireNoError(t, err)

	if strings.Contains(string(seg.State), billingProvisioned) {
		t.Error("the state holds a default")
	}

	restored := newTestMock()
	requireNoError(t, restored.Restore(ctx, seg))
	checkTableDefaults(t, restored)
	requireNoError(t, restored.ValidateTableUpdate(ctx, "t", &driver.TableUpdate{Throughput: &driver.Throughput{Read: 1, Write: 1}}))

	info, err := restored.DescribeBackup(ctx, backup.BackupArn)
	requireNoError(t, err)
	assertEqual(t, billingProvisioned, info.SourceTable.BillingMode)
}

func checkTableDefaults(t *testing.T, m *Mock) {
	t.Helper()

	cfg, err := m.DescribeTable(context.Background(), "t")
	requireNoError(t, err)
	assertEqual(t, billingProvisioned, cfg.BillingMode)
	assertEqual(t, tableClassStandard, cfg.TableClass)
	assertEqual(t, projectionAll, cfg.GSIs[0].Projection)
	assertEqual(t, projectionAll, cfg.LSIs[0].Projection)
}

func TestValidateTableUpdate(t *testing.T) {
	m, ctx := newTestMock(), context.Background()
	requireNoError(t, m.CreateTable(ctx, driver.TableConfig{
		Name: "fixed", PartitionKey: "id", ReadCapacityUnits: 2, WriteCapacityUnits: 3,
	}))
	requireNoError(t, m.CreateTable(ctx, driver.TableConfig{
		Name: "demand", PartitionKey: "id", BillingMode: billingPayPerRequest, GSIs: []driver.GSIConfig{{Name: "by-x", PartitionKey: "x"}},
	}))

	defs := []driver.AttributeDef{{Name: "x", Type: "S"}}
	index := func(name string, units driver.Throughput) driver.IndexUpdate {
		return driver.IndexUpdate{Create: &driver.GSIConfig{Name: name, PartitionKey: "x"}, Throughput: units}
	}
	one := driver.Throughput{Read: 1, Write: 1}

	for _, tc := range []struct {
		name, table string
		update      driver.TableUpdate
		code        cerrors.Code
		text        string
	}{
		{"no table", "none", driver.TableUpdate{}, cerrors.NotFound, "table none not found"},
		{"no table, index capacity", "none", driver.TableUpdate{
			BillingMode: billingPayPerRequest, Attributes: defs, Indexes: []driver.IndexUpdate{index("n", one)},
		}, cerrors.InvalidArgument, "Neither ReadCapacityUnits"},
		{"key not defined", "fixed", driver.TableUpdate{Indexes: []driver.IndexUpdate{index("n", one)}},
			cerrors.InvalidArgument, "Missing attributes: x"},
		{"index capacity", "fixed", driver.TableUpdate{Attributes: defs, Indexes: []driver.IndexUpdate{index("n", driver.Throughput{})}},
			cerrors.InvalidArgument, "must be specified when"},
		{"index capacity on demand", "demand", driver.TableUpdate{Attributes: defs, Indexes: []driver.IndexUpdate{index("n", one)}},
			cerrors.InvalidArgument, "Neither ReadCapacityUnits"},
		{"index exists", "demand", driver.TableUpdate{Attributes: defs, Indexes: []driver.IndexUpdate{index("by-x", driver.Throughput{})}},
			cerrors.AlreadyExists, "index by-x already exists"},
		{"index without a name", "demand", driver.TableUpdate{Attributes: defs, Indexes: []driver.IndexUpdate{index("", driver.Throughput{})}},
			cerrors.InvalidArgument, "index name must not be empty"},
		{"index missing", "fixed", driver.TableUpdate{Throughput: &driver.Throughput{Read: 9}, Indexes: []driver.IndexUpdate{{Delete: "n"}}},
			cerrors.NotFound, "index n not found"},
		{"capacity on demand", "demand", driver.TableUpdate{Throughput: &one}, cerrors.InvalidArgument, "Neither ReadCapacityUnits"},
		{"no capacity", "demand", driver.TableUpdate{BillingMode: billingProvisioned}, cerrors.InvalidArgument, "must be specified when"},
		{"negative", "fixed", driver.TableUpdate{Throughput: &driver.Throughput{Read: -1}}, cerrors.InvalidArgument, "'-1'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantRefusal(t, m.ValidateTableUpdate(ctx, tc.table, &tc.update), tc.code, tc.text)
		})
	}

	// An index can take the name of one the same request deletes.
	requireNoError(t, m.ValidateTableUpdate(ctx, "demand", &driver.TableUpdate{
		Attributes: defs, Indexes: []driver.IndexUpdate{{Delete: "by-x"}, index("by-x", driver.Throughput{})},
	}))
	requireNoError(t, m.ValidateTableUpdate(ctx, "fixed", &driver.TableUpdate{Throughput: &driver.Throughput{Read: 5}}))
}

func TestUpdateThroughputChecks(t *testing.T) {
	m, ctx := newTestMock(), context.Background()
	requireNoError(t, m.CreateTable(ctx, driver.TableConfig{Name: "t", PartitionKey: "id", BillingMode: billingPayPerRequest}))

	wantRefusal(t, m.UpdateThroughput(ctx, "t", billingProvisioned, 0, 0), cerrors.InvalidArgument, "must be specified when")
	wantRefusal(t, m.UpdateThroughput(ctx, "t", "", 1, 1), cerrors.InvalidArgument, "Neither ReadCapacityUnits")

	cfg, err := m.DescribeTable(ctx, "t")
	requireNoError(t, err)
	assertEqual(t, billingPayPerRequest, cfg.BillingMode)

	requireNoError(t, m.UpdateThroughput(ctx, "t", billingProvisioned, 1, 2))
}

func TestFindStream(t *testing.T) {
	m, ctx := newTestMock(), context.Background()
	requireNoError(t, m.CreateTable(ctx, driver.TableConfig{Name: "t", PartitionKey: "id", StreamEnabled: true}))

	cfg, err := m.DescribeTable(ctx, "t")
	requireNoError(t, err)

	found, err := m.FindStream(ctx, cfg.StreamArn)
	requireNoError(t, err)
	assertEqual(t, "t", found.Name)

	requireNoError(t, m.UpdateStreamConfig(ctx, "t", driver.StreamConfig{}))

	_, err = m.FindStream(ctx, cfg.StreamArn)
	wantRefusal(t, err, cerrors.NotFound, "not found")
}

// TestDescribedIndexesStay proves an index change does not reach a table
// described before it.
func TestDescribedIndexesStay(t *testing.T) {
	m, ctx := newTestMock(), context.Background()
	requireNoError(t, m.CreateTable(ctx, driver.TableConfig{
		Name: "t", PartitionKey: "id", GSIs: []driver.GSIConfig{{Name: "a", PartitionKey: "a"}, {Name: "b", PartitionKey: "b"}},
	}))

	before, err := m.DescribeTable(ctx, "t")
	requireNoError(t, err)
	requireNoError(t, m.DeleteIndex(ctx, "t", "a"))

	_, err = m.CreateIndex(ctx, "t", driver.GSIConfig{Name: "c", PartitionKey: "c"})
	requireNoError(t, err)
	assertEqual(t, "a", before.GSIs[0].Name)
	assertEqual(t, "b", before.GSIs[1].Name)

	after, err := m.DescribeTable(ctx, "t")
	requireNoError(t, err)
	assertEqual(t, 2, len(after.GSIs))
	assertEqual(t, projectionAll, after.GSIs[1].Projection)
}
