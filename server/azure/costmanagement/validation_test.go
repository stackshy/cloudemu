package costmanagement_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

// TestQueryUsageValidation pins the HTTP status of a broken Cost Management
// query: Azure requires type, timeframe and dataset, and type and timeframe
// must be values its enums define.
func TestQueryUsageValidation(t *testing.T) {
	endpoint := sdkconfig.WithAPIVersion(
		newCostServerURL(t)+"/"+subscriptionScope+"/providers/Microsoft.CostManagement/query", "2023-11-01")

	for _, tc := range []struct {
		name   string
		body   string
		status int
	}{
		{"empty body", `{}`, http.StatusBadRequest},
		{"unknown type and timeframe", `{"type":"Bogus","timeframe":"Never","dataset":{}}`, http.StatusBadRequest},
		{"unknown type", `{"type":"Bogus","timeframe":"MonthToDate","dataset":{}}`, http.StatusBadRequest},
		{"unknown timeframe", `{"type":"ActualCost","timeframe":"Never","dataset":{}}`, http.StatusBadRequest},
		{"missing dataset", `{"type":"ActualCost","timeframe":"MonthToDate"}`, http.StatusBadRequest},
		{"empty dataset", `{"type":"ActualCost","timeframe":"MonthToDate","dataset":{}}`, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, endpoint, bytes.NewBufferString(tc.body))
			require.NoError(t, err)
			req.Header.Set("Content-Type", "application/json")

			resp, err := http.DefaultClient.Do(req)
			require.NoError(t, err)

			defer resp.Body.Close()

			assert.Equal(t, tc.status, resp.StatusCode)

			if tc.status != http.StatusOK {
				var envelope struct {
					Error struct {
						Code    string `json:"code"`
						Message string `json:"message"`
					} `json:"error"`
				}
				require.NoError(t, json.NewDecoder(resp.Body).Decode(&envelope))
				assert.Equal(t, "InvalidParameter", envelope.Error.Code)
				assert.NotEmpty(t, envelope.Error.Message)

				return
			}

			var out costQueryResponse
			require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))

			names := make([]string, 0, len(out.Properties.Columns))
			for _, c := range out.Properties.Columns {
				names = append(names, c.Name)
			}

			assert.Equal(t, []string{"Cost", "Currency"}, names)
			require.Len(t, out.Properties.Rows, 1)

			cost, ok := out.Properties.Rows[0][0].(float64)
			require.True(t, ok, "cost is %T, want number", out.Properties.Rows[0][0])
			assert.Positive(t, cost)
			assert.Equal(t, "USD", out.Properties.Rows[0][1])
		})
	}
}
