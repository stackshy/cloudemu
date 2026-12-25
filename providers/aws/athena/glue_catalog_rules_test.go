package athena

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/athena/driver"
	gluedriver "github.com/stackshy/cloudemu/v2/services/glue/driver"
)

func TestGetDatabaseMissingIsMetadataException(t *testing.T) {
	m, _ := newGlueMock(t)

	_, err := m.GetDatabase(context.Background(), "", "ghost")
	requireException(t, err, driver.ExMetadata)

	if got := err.Error(); got != "NotFound: Database ghost not found" {
		t.Fatalf("error = %q", got)
	}
}

func TestListTableMetadataExpressionIsRegex(t *testing.T) {
	m, g := newGlueMock(t)
	ctx := context.Background()

	requireNoError(t, g.CreateDatabase(ctx, "", gluedriver.Database{Name: "db"}), "CreateDatabase")

	for _, name := range []string{"sales", "sales_2024", "sales_2025", "returns"} {
		requireNoError(t, g.CreateTable(ctx, "", "db", gluedriver.Table{Name: name}), "CreateTable "+name)
	}

	cases := []struct {
		expr string
		want []string
	}{
		{"sales_.*", []string{"sales_2024", "sales_2025"}},
		{"SALES_2*", []string{"sales_2024", "sales_2025"}},
		{"sales_202[4]", []string{"sales_2024"}},
		{"ret*|sales", []string{"returns", "sales"}},
		{"*", []string{"returns", "sales", "sales_2024", "sales_2025"}},
	}

	for _, tc := range cases {
		got, _, err := m.ListTableMetadata(ctx, "", "db", tc.expr, driver.Pagination{})
		requireNoError(t, err, "ListTableMetadata "+tc.expr)

		names := make([]string, len(got))
		for i := range got {
			names[i] = got[i].Name
		}

		if len(names) != len(tc.want) {
			t.Fatalf("%q matched %v, want %v", tc.expr, names, tc.want)
		}

		for i := range names {
			if names[i] != tc.want[i] {
				t.Fatalf("%q matched %v, want %v", tc.expr, names, tc.want)
			}
		}
	}

	_, _, err := m.ListTableMetadata(ctx, "", "db", "sales_(", driver.Pagination{})
	requireException(t, err, driver.ExInvalidRequest)
}

func TestCatalogListMaxResultsRange(t *testing.T) {
	m, g := newGlueMock(t)
	ctx := context.Background()

	requireNoError(t, g.CreateDatabase(ctx, "", gluedriver.Database{Name: "db"}), "CreateDatabase")

	for _, n := range []int32{-1, 51} {
		_, _, err := m.ListDatabases(ctx, "", driver.Pagination{MaxResults: n})
		requireException(t, err, driver.ExInvalidRequest)

		_, _, err = m.ListTableMetadata(ctx, "", "db", "", driver.Pagination{MaxResults: n})
		requireException(t, err, driver.ExInvalidRequest)
	}

	for _, n := range []int32{0, 1, 50} {
		_, _, err := m.ListDatabases(ctx, "", driver.Pagination{MaxResults: n})
		requireNoError(t, err, "ListDatabases in range")

		_, _, err = m.ListTableMetadata(ctx, "", "db", "", driver.Pagination{MaxResults: n})
		requireNoError(t, err, "ListTableMetadata in range")
	}
}

func TestEnforcedWorkGroupWithoutLocationRejectsClientLocation(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	requireNoError(t, m.CreateWorkGroup(ctx, driver.WorkGroup{
		Name:          "wg",
		Configuration: driver.WorkGroupConfiguration{EnforceWorkGroupConfiguration: ptr(true)},
	}), "CreateWorkGroup")

	_, err := m.StartQueryExecution(ctx, driver.StartQueryExecutionInput{
		QueryString:         "SELECT 1",
		WorkGroup:           "wg",
		ResultConfiguration: &driver.ResultConfiguration{OutputLocation: "s3://client/"},
	})
	requireException(t, err, driver.ExInvalidRequest)
}

func TestPrimaryWorkGroupDoesNotOverrideClient(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	wg, err := m.GetWorkGroup(ctx, driver.DefaultWorkGroup)
	requireNoError(t, err, "GetWorkGroup primary")

	if e := wg.Configuration.EnforceWorkGroupConfiguration; e == nil || *e {
		t.Fatalf("primary EnforceWorkGroupConfiguration = %v, want false", e)
	}

	qe := runQuery(t, m, driver.StartQueryExecutionInput{QueryString: "SELECT 1"})
	if want := "s3://out/" + qe.QueryExecutionID + ".csv"; qe.ResultConfiguration.OutputLocation != want {
		t.Fatalf("OutputLocation = %q, want %q", qe.ResultConfiguration.OutputLocation, want)
	}
}
