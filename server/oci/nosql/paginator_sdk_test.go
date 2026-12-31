package nosql_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/oracle/oci-go-sdk/v65/common"
	ocisdk "github.com/oracle/oci-go-sdk/v65/nosql"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

// TestQueryScanPaginators walks SELECT * FROM users with the oci-go-sdk,
// two rows a page. The change after the first page deletes a row of that
// page, and the walk goes on right after the page.
func TestQueryScanPaginators(t *testing.T) {
	h, _ := newHandler(t)
	createTable(t, h)

	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)

	cfg, err := sdkconfig.OCI()
	require.NoError(t, err)

	c, err := ocisdk.NewNosqlClientWithConfigurationProvider(cfg)
	require.NoError(t, err)

	c.Host = ts.URL
	ctx := context.Background()

	for i := range 7 {
		_, err := c.UpdateRow(ctx, ocisdk.UpdateRowRequest{
			TableNameOrId: common.String("users"),
			UpdateRowDetails: ocisdk.UpdateRowDetails{
				CompartmentId: common.String(compartmentA),
				Value:         map[string]any{"id": i, "email": fmt.Sprintf("u%d@example.com", i), "name": "n"},
			},
		})
		require.NoError(t, err)
	}

	query := func(token *string, limit int) (ocisdk.QueryResponse, error) {
		return c.Query(ctx, ocisdk.QueryRequest{
			QueryDetails: ocisdk.QueryDetails{CompartmentId: common.String(compartmentA), Statement: common.String("SELECT * FROM users")},
			Limit:        common.Int(limit),
			Page:         token,
		})
	}

	newPager := func() drivertest.Pager {
		return drivertest.TokenPager(func(token *string) ([]string, *string, error) {
			out, err := query(token, 2)
			if err != nil {
				return nil, nil, err
			}

			ids := make([]string, 0, len(out.Items))
			for _, it := range out.Items {
				ids = append(ids, fmt.Sprint(it["email"]))
			}

			return ids, out.OpcNextPage, nil
		})
	}

	drivertest.CheckKeyedPages(t, newPager, func(first []string) {
		_, err := c.DeleteRow(ctx, ocisdk.DeleteRowRequest{
			TableNameOrId: common.String("users"), CompartmentId: common.String(compartmentA),
			Key: []string{"id:" + first[0][1:2], "email:" + first[0]},
		})
		require.NoError(t, err)
	})

	_, err = query(common.String("not a token"), 2)
	require.Error(t, err, "a page token the emulator never issued")
}
