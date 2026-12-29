package driver

import (
	"context"
	"time"
)

// MetricDataRequest is a CloudWatch GetMetricData request without its page.
type MetricDataRequest struct {
	Queries            []MetricDataQuery
	StartTime, EndTime time.Time
	// ScanBy orders the points: TimestampDescending, the default, or
	// TimestampAscending.
	ScanBy string
	// TokenErr is what is wrong with the page token, which the caller reads.
	// It is returned after the check of ScanBy and before the other checks.
	TokenErr error
}

// MetricDataSeries is one series a query returns, with its points in ScanBy
// order. A query has any number of series, all with its ID.
type MetricDataSeries struct {
	ID         string
	Label      string
	Timestamps []time.Time
	Values     []float64
}

// MetricDataQuerier is an OPTIONAL capability, discovered by type assertion:
// AWS CloudWatch evaluates several queries, with metric math, in one call.
type MetricDataQuerier interface {
	QueryMetricData(ctx context.Context, req *MetricDataRequest) ([]MetricDataSeries, error)
}

// MetricWidgetRequest is a CloudWatch GetMetricWidgetImage request.
type MetricWidgetRequest struct {
	// Widget is the MetricWidget JSON.
	Widget string
	// Format is the OutputFormat: png, the default, or image/png.
	Format string
	// RawImage says that the caller can answer with the image itself, which
	// image/png asks for.
	RawImage bool
}

// MetricWidgetRenderer is an OPTIONAL capability, discovered by type assertion:
// AWS CloudWatch draws a metric widget.
type MetricWidgetRenderer interface {
	// MetricWidgetImage returns the widget as a PNG.
	MetricWidgetImage(ctx context.Context, req *MetricWidgetRequest) ([]byte, error)
}
