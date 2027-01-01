package monitoring

import (
	"testing"

	"github.com/stretchr/testify/assert"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// The library refuses what the API refuses, with the same message.
func TestInvalidInput(t *testing.T) {
	m, _ := newMock(t)
	ctx := t.Context()

	_, suppressed := m.CreateOCIAlarm(ctx, driver.OCIAlarmSpec{Unsupported: []string{"suppression"}})
	_, updated := m.UpdateOCIAlarm(ctx, "none", driver.OCIAlarmSpec{Unsupported: []string{"overrides"}})
	_, noQuery := m.SummarizeOCIMetrics(ctx, "c", driver.OCIMetricQuery{Namespace: "ns"})

	for _, tt := range []struct {
		name string
		err  error
		want string
	}{
		{"alarm with a suppression", suppressed, "alarm suppression is not supported by this emulator"},
		{"update of an alarm with overrides", updated, "alarm overrides is not supported by this emulator"},
		{"no metric data", m.PostOCIMetricData(ctx, nil), "metricData is required"},
		{"too much metric data", m.PostOCIMetricData(ctx, make([]driver.OCIMetricData, maxMetricDataEntries+1)),
			"metricData holds 51 entries, more than the 50 one request accepts"},
		{"metric data without a compartment", m.PostOCIMetricData(ctx, make([]driver.OCIMetricData, 1)),
			"compartmentId is required on every metricData entry"},
		{"summary without a query", noQuery, "query is required"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(tt.err))
			assert.Equal(t, tt.want, cerrors.Message(tt.err))
		})
	}
}
