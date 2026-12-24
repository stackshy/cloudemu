package cloudwatch_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awscw "github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
)

func searchPeriodForm(expr string) url.Values {
	return url.Values{
		"Action":                                {"GetMetricData"},
		"StartTime":                             {time.Now().Add(-20 * time.Minute).UTC().Format(time.RFC3339)},
		"EndTime":                               {time.Now().UTC().Format(time.RFC3339)},
		"MetricDataQueries.member.1.Id":         {"e1"},
		"MetricDataQueries.member.1.Expression": {expr},
	}
}

// A bad SEARCH period was only rejected when the search found a metric,
// because the check ran when the metric was read. It now fails either way,
// with the same InvalidParameterValue.
func TestGetMetricDataSearchPeriodValidation(t *testing.T) {
	post := newPeriodPoster(t)

	for _, ns := range []string{"App", "NoSuchNamespace"} {
		for _, p := range []string{"9223372037", "36028797018963968", "9223372036854775808", "61", "15"} {
			t.Run("invalid "+ns+" "+p, func(t *testing.T) {
				code, body := post(searchPeriodForm("FILL(SEARCH('{" + ns + "} MetricName=\"Latency\"','Sum'," + p + "),0)"))
				if code != http.StatusBadRequest || !strings.Contains(body, "<Code>InvalidParameterValue</Code>") ||
					!strings.Contains(body, "for parameter Period is not a valid period") {
					t.Fatalf("want 400 InvalidParameterValue, got code=%d body=%s", code, body)
				}
			})
		}

		for _, p := range []string{"1", "60", "300"} {
			t.Run("valid "+ns+" "+p, func(t *testing.T) {
				if code, body := post(searchPeriodForm("FILL(SEARCH('{" + ns + "} MetricName=\"Latency\"','Sum'," + p + "),0)")); code != http.StatusOK {
					t.Fatalf("code=%d body=%s", code, body)
				}
			})
		}
	}
}

// FILL over SEARCH fills on the SEARCH period on both protocols.
func TestGetMetricDataFillOverSearchPeriod(t *testing.T) {
	for _, p := range cwProtocols() {
		t.Run(p.name, func(t *testing.T) {
			w := p.build(t, nil)
			start, _ := seedGappy(t, w)

			out, code := w.getMetricData(t, &awscw.GetMetricDataInput{
				StartTime: aws.Time(start), EndTime: aws.Time(start.Add(20 * time.Minute)),
				ScanBy: cwtypes.ScanByTimestampAscending,
				MetricDataQueries: []cwtypes.MetricDataQuery{
					exprQuery("e1", `FILL(SEARCH('{F/App,Host} MetricName="Gap" Host="a"', 'Sum', 300), 0)`),
				},
			})
			if code != "" {
				t.Fatalf("GetMetricData error %s", code)
			}

			if len(out.MetricDataResults) != 1 {
				t.Fatalf("rows = %d, want 1", len(out.MetricDataResults))
			}

			row := out.MetricDataResults[0]
			if !floatsEqual(row.Values, []float64{12, 0, 0, 0}) {
				t.Errorf("values = %v, want [12 0 0 0]", row.Values)
			}

			for i := 1; i < len(row.Timestamps); i++ {
				if d := row.Timestamps[i].Sub(row.Timestamps[i-1]); d != 5*time.Minute {
					t.Errorf("step %d = %v, want 5m", i, d)
				}
			}
		})
	}
}
