package dynamodb

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

func TestSelectRules(t *testing.T) {
	m := newTestMock()

	refused := func(message, sel string, projection bool) drivertest.Refusal {
		return drivertest.Refusal{Name: sel, Message: message, Call: func() error {
			_, err := m.Query(context.Background(), driver.QueryInput{Table: "none", Select: sel, ProjectionRequested: projection})

			return err
		}}
	}

	drivertest.RunRefusals(t, []drivertest.Refusal{
		refused("Unknown value for Select: X", "X", false),
		refused("Select type SPECIFIC_ATTRIBUTES requires a ProjectionExpression to be specified", "SPECIFIC_ATTRIBUTES", false),
		refused("Select type ALL_PROJECTED_ATTRIBUTES is only valid when querying or scanning an index", "ALL_PROJECTED_ATTRIBUTES", false),
		refused("Cannot specify both ProjectionExpression and Select, unless Select is SPECIFIC_ATTRIBUTES", "COUNT", true),
		{Name: "scan", Message: "Unknown value for Select: X", Call: func() error {
			_, err := m.Scan(context.Background(), driver.ScanInput{Table: "none", Select: "X"})

			return err
		}},
	})
}
