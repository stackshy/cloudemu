package cloudwatch_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cwprovider "github.com/stackshy/cloudemu/v2/providers/aws/cloudwatch"
	cwserver "github.com/stackshy/cloudemu/v2/server/aws/cloudwatch"
)

// TestRefusalOrder pins which answer comes first when a request breaks several
// rules, on the operations whose checks are split over the page token.
func TestRefusalOrder(t *testing.T) {
	h := cwserver.New(cwprovider.New(config.NewOptions()))

	for _, tc := range []struct{ op, body, want string }{
		{"GetMetricData", `{"ScanBy":"Up","NextToken":"!","MetricDataQueries":[{"Id":"a","MetricStat":{"Metric":{"Namespace":"N","MetricName":"M"},"Period":7,"Stat":"Sum"}}]}`, `{"__type":"ValidationException","message":"1 validation error detected: Value 'Up' at 'scanBy' failed to satisfy constraint: Member must satisfy enum value set: [TimestampDescending, TimestampAscending]"}`},
		{"GetMetricData", `{"NextToken":"!","MetricDataQueries":[{"Id":"a","MetricStat":{"Metric":{"Namespace":"N","MetricName":"M"},"Period":7,"Stat":"Sum"}}]}`, `{"__type":"InvalidNextToken","message":"The value ! for parameter NextToken is invalid."}`},
		{"GetMetricData", `{"MetricDataQueries":[{"Id":"A","MetricStat":{"Metric":{"Namespace":"N","MetricName":"M"},"Period":7,"Stat":"Sum"}}]}`, `{"__type":"InvalidParameterValueException","message":"The value 7 for parameter MetricDataQueries.member.1.MetricStat.Period is not a valid period. Valid periods are 1, 5, 10, 20, 30, 60 and any multiple of 60."}`},
		{"GetMetricData", `{"MetricDataQueries":[{"Id":"a","Expression":"SEARCH('x','Sum',7)","Period":9}]}`, `{"__type":"InvalidParameterValueException","message":"The value 9 for parameter MetricDataQueries.member.1.Period is not a valid period. Valid periods are 1, 5, 10, 20, 30, 60 and any multiple of 60."}`},
		{"ListMetrics", `{"RecentlyActive":"PT4H","NextToken":"!"}`, `{"__type":"InvalidParameterValueException","message":"The value ! for parameter NextToken is invalid."}`},
		{"ListMetrics", `{"RecentlyActive":"PT4H"}`, `{"__type":"InvalidParameterValueException","message":"The parameter RecentlyActive must be a value in the set [PT3H]."}`},
		{"DescribeAnomalyDetectors", `{"AnomalyDetectorTypes":["x"],"MaxResults":0,"NextToken":"!"}`, `{"__type":"InvalidParameterValueException","message":"The value x for parameter AnomalyDetectorTypes is not valid. Valid values are SINGLE_METRIC and METRIC_MATH."}`},
		{"DescribeAnomalyDetectors", `{"MaxResults":0,"NextToken":"!"}`, `{"__type":"InvalidParameterValueException","message":"The value 0 for parameter MaxResults is not valid. It must be between 1 and 100."}`},
		{"DescribeAnomalyDetectors", `{"MaxResults":101}`, `{"__type":"InvalidParameterValueException","message":"The value 101 for parameter MaxResults is not valid. It must be between 1 and 100."}`},
		{"PutAnomalyDetector", `{"MetricMathAnomalyDetector":{"MetricDataQueries":[]},"Configuration":{"MetricTimezone":"zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz"}}`, `{"__type":"MissingRequiredParameterException","message":"The parameter MetricDataQueries is required."}`},
		{"DeleteAnomalyDetector", `{"MetricMathAnomalyDetector":{}}`, `{"__type":"MissingRequiredParameterException","message":"The parameter MetricDataQueries is required."}`},
		{"GetMetricWidgetImage", `{"OutputFormat":"gif"}`, `{"__type":"MissingRequiredParameterException","message":"The parameter MetricWidget is required."}`},
		{"GetMetricWidgetImage", `{"MetricWidget":"{","OutputFormat":"image/png"}`, `{"__type":"InvalidParameterValueException","message":"Invalid OutputFormat 'image/png'. Only PNG images are supported."}`},
		{"GetMetricWidgetImage", `{"MetricWidget":"{\"metrics\":[[\"N\"]],\"width\":0,\"start\":\"x\",\"period\":7}"}`, `{"__type":"InvalidParameterValueException","message":"The width 0 is not valid. Valid values are 1-2000."}`},
		{"GetMetricWidgetImage", `{"MetricWidget":"{\"metrics\":[[\"N\"]],\"start\":\"x\",\"period\":7}"}`, `{"__type":"InvalidParameterValueException","message":"The start value 'x' is not an ISO 8601 time or duration."}`},
		{"GetMetricWidgetImage", `{"MetricWidget":"{\"metrics\":[[\"N\"]],\"period\":7}"}`, `{"__type":"InvalidParameterValueException","message":"The value 7 for parameter period is not a valid period. Valid periods are 1, 5, 10, 20, 30, 60 and any multiple of 60."}`},
		{"GetMetricWidgetImage", `{"MetricWidget":"{\"metrics\":[[\"N\"]]}"}`, `{"__type":"InvalidParameterValueException","message":"metrics row 1: a metric needs a namespace, a name and whole dimension name and value pairs"}`},
		{"GetMetricWidgetImage", `{"MetricWidget":"{\"metrics\":[[\"N\",\"M\",{\"id\":\"a\",\"period\":7}],[\"N\",\"M\",{\"id\":\"a\"}]]}"}`, `{"__type":"InvalidParameterValueException","message":"The id 'a' is used more than once."}`},
		{"GetMetricWidgetImage", `{"MetricWidget":"{\"metrics\":[[\"N\",\"M\",{\"id\":\"A\",\"period\":7}]]}"}`, `{"__type":"InvalidParameterValueException","message":"The value 7 for parameter metrics row 1 period is not a valid period. Valid periods are 1, 5, 10, 20, 30, 60 and any multiple of 60."}`},
	} {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body))
		r.Header.Set("X-Amz-Target", "GraniteServiceVersion20100801."+tc.op)
		r.Header.Set("Content-Type", "application/x-amz-json-1.0")

		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)

		if got := strings.TrimSpace(w.Body.String()); w.Code != http.StatusBadRequest || got != tc.want {
			t.Errorf("%s = %d %s, want 400 %s", tc.body, w.Code, got, tc.want)
		}
	}
}
