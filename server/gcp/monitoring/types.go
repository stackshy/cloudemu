package monitoring

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// GCP Cloud Monitoring REST shapes.

// timeSeries is one Cloud Monitoring time series: a metric+resource label set
// and its points.
type timeSeries struct {
	Metric     metricRef    `json:"metric"`
	Resource   monitoredRes `json:"resource"`
	MetricKind string       `json:"metricKind,omitempty"`
	ValueType  string       `json:"valueType,omitempty"`
	Unit       string       `json:"unit,omitempty"`
	Points     []point      `json:"points,omitempty"`
}

type metricRef struct {
	Type   string            `json:"type"`
	Labels map[string]string `json:"labels,omitempty"`
}

type monitoredRes struct {
	Type   string            `json:"type"`
	Labels map[string]string `json:"labels,omitempty"`
}

type point struct {
	Interval timeInterval `json:"interval"`
	Value    typedValue   `json:"value"`
}

type timeInterval struct {
	StartTime string `json:"startTime,omitempty"`
	EndTime   string `json:"endTime,omitempty"`
}

type typedValue struct {
	BoolValue         *bool          `json:"boolValue,omitempty"`
	Int64Value        *int64Text     `json:"int64Value,omitempty"`
	DoubleValue       *float64       `json:"doubleValue,omitempty"`
	StringValue       *string        `json:"stringValue,omitempty"`
	DistributionValue map[string]any `json:"distributionValue,omitempty"`
}

// int64Text is a proto3 JSON int64: written as a string, read as a string or a
// number.
type int64Text string

// UnmarshalJSON implements json.Unmarshaler.
func (t *int64Text) UnmarshalJSON(b []byte) error {
	*t = int64Text(strings.Trim(string(b), `"`))

	return nil
}

type listTimeSeriesResponse struct {
	TimeSeries    []timeSeries `json:"timeSeries,omitempty"`
	NextPageToken string       `json:"nextPageToken,omitempty"`
}

type createTimeSeriesRequest struct {
	TimeSeries []timeSeries `json:"timeSeries"`
}

type errorEnvelope struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Status  string `json:"status,omitempty"`
}

var errBadField = errors.New("had an invalid value")

func fieldError(field, value string) error {
	return fmt.Errorf("field %s %w: %q", field, errBadField, value)
}

func parseTime(field, s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}

	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, fieldError(field, s)
	}

	return t, nil
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func toDriverSeries(s *timeSeries) (mondriver.GCPTimeSeries, error) {
	out := mondriver.GCPTimeSeries{
		MetricType: s.Metric.Type, MetricLabels: s.Metric.Labels,
		ResourceType: s.Resource.Type, ResourceLabels: s.Resource.Labels,
		MetricKind: s.MetricKind, ValueType: s.ValueType, Unit: s.Unit,
	}

	for _, p := range s.Points {
		start, err := parseTime("interval.start_time", p.Interval.StartTime)
		if err != nil {
			return out, err
		}

		end, err := parseTime("interval.end_time", p.Interval.EndTime)
		if err != nil {
			return out, err
		}

		v := p.Value
		value := mondriver.GCPValue{Bool: v.BoolValue, Double: v.DoubleValue, String: v.StringValue, Distribution: v.DistributionValue}

		if v.Int64Value != nil {
			n, err := strconv.ParseInt(string(*v.Int64Value), 10, 64)
			if err != nil {
				return out, fieldError("value.int64_value", string(*v.Int64Value))
			}

			value.Int64 = &n
		}

		out.Points = append(out.Points, mondriver.GCPPoint{StartTime: start, EndTime: end, Value: value})
	}

	return out, nil
}

func toWireSeries(s *mondriver.GCPTimeSeries) timeSeries {
	out := timeSeries{
		Metric:     metricRef{Type: s.MetricType, Labels: s.MetricLabels},
		Resource:   monitoredRes{Type: s.ResourceType, Labels: s.ResourceLabels},
		MetricKind: s.MetricKind, ValueType: s.ValueType, Unit: s.Unit,
	}

	for i := range s.Points {
		p := &s.Points[i]
		v := typedValue{
			BoolValue: p.Value.Bool, DoubleValue: p.Value.Double,
			StringValue: p.Value.String, DistributionValue: p.Value.Distribution,
		}

		if p.Value.Int64 != nil {
			n := int64Text(strconv.FormatInt(*p.Value.Int64, 10))
			v.Int64Value = &n
		}

		out.Points = append(out.Points, point{
			Interval: timeInterval{StartTime: formatTime(p.StartTime), EndTime: formatTime(p.EndTime)},
			Value:    v,
		})
	}

	return out
}
