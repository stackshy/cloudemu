package cloudwatch

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/monitoring/metricmath"
)

// GetMetricWidgetImage limits from the API reference and the MetricWidget
// structure page.
const (
	maxWidgetMetrics  = 100
	maxWidgetBytes    = 100 * 1024
	maxWidgetSeries   = 500
	minWidgetSize     = 1
	maxWidgetSize     = 2000
	defaultWidgetW    = 600
	defaultWidgetH    = 400
	defaultWidgetStat = "Average"
	defaultWidgetPer  = 300

	formatPNG      = "png"
	formatImagePNG = "image/png"
)

// widgetSpec is the part of the MetricWidget JSON the renderer reads. Other
// members (title, legend, annotations, theme and so on) are accepted and
// ignored.
type widgetSpec struct {
	Metrics [][]json.RawMessage `json:"metrics"`
	Start   string              `json:"start"`
	End     string              `json:"end"`
	Period  int                 `json:"period"`
	Stat    string              `json:"stat"`
	View    string              `json:"view"`
	Width   *int                `json:"width"`
	Height  *int                `json:"height"`
	YAxis   struct {
		Left struct {
			Min *float64 `json:"min"`
			Max *float64 `json:"max"`
		} `json:"left"`
	} `json:"yAxis"`
}

// widgetOptions is the trailing options object of a metrics row.
type widgetOptions struct {
	ID         string `json:"id"`
	Stat       string `json:"stat"`
	Label      string `json:"label"`
	Period     int    `json:"period"`
	Visible    *bool  `json:"visible"`
	Expression string `json:"expression"`
}

// widgetRanger is the AWS-local capability that resolves a widget's start and
// end on the provider clock.
type widgetRanger interface {
	WidgetRange(start, end string) (time.Time, time.Time, error)
}

func widgetErr(format string, a ...any) error {
	return newWireError(errInvalidParameterValue, fmt.Sprintf(format, a...))
}

// widgetImageCore validates the widget, evaluates its metrics and renders the
// PNG. raw reports whether the caller can send a raw image body.
func (h *Handler) widgetImageCore(ctx context.Context, widget, format string, raw bool) ([]byte, error) {
	if err := checkWidgetRequest(widget, format, raw); err != nil {
		return nil, err
	}

	spec, err := parseWidget(widget)
	if err != nil {
		return nil, err
	}

	width, height, err := widgetSize(spec)
	if err != nil {
		return nil, err
	}

	ranger, ok := h.monitoring.(widgetRanger)
	if !ok {
		return nil, newWireError(errUnknownOperation, "metric widget images are not supported")
	}

	start, end, err := ranger.WidgetRange(spec.Start, spec.End)
	if err != nil {
		return nil, invalidParameterError(err)
	}

	series, err := h.widgetSeries(ctx, spec, start, end)
	if err != nil {
		return nil, err
	}

	return renderLineChart(width, height, start, end, series, spec.YAxis.Left.Min, spec.YAxis.Left.Max), nil
}

func checkWidgetRequest(widget, format string, raw bool) error {
	if widget == "" {
		return newWireError(errMissingParameter, "The parameter MetricWidget is required.")
	}

	if format != "" && format != formatPNG && (format != formatImagePNG || !raw) {
		return widgetErr("Invalid OutputFormat '%s'. Only PNG images are supported.", format)
	}

	if len(widget) > maxWidgetBytes {
		return widgetErr("The MetricWidget is larger than %d bytes.", maxWidgetBytes)
	}

	return nil
}

// widgetSeries evaluates the visible rows of the widget.
func (h *Handler) widgetSeries(ctx context.Context, spec *widgetSpec, start, end time.Time) ([]plotSeries, error) {
	cbrs, err := h.widgetQueries(spec)
	if err != nil {
		return nil, err
	}

	queries := toDriverQueries(cbrs)
	if err := validateMetricDataQueries(queries); err != nil {
		return nil, err
	}

	eval := h.metricDataEvaluator(ctx, queries, start, end)

	var series []plotSeries

	for i := range cbrs {
		if !metricmath.ReturnsData(&queries[i]) {
			continue
		}

		rows, rerr := metricDataRows(eval, &cbrs[i], false)
		if rerr != nil {
			return nil, invalidParameterError(rerr)
		}

		for j := range rows {
			series = append(series, plotSeries{times: rows[j].Timestamps, values: rows[j].Values})
		}
	}

	return series[:min(len(series), maxWidgetSeries)], nil
}

func parseWidget(widget string) (*widgetSpec, error) {
	var spec widgetSpec

	if err := json.Unmarshal([]byte(widget), &spec); err != nil {
		return nil, widgetErr("The MetricWidget is not valid JSON: %s", err.Error())
	}

	switch {
	case len(spec.Metrics) == 0:
		return nil, widgetErr("The MetricWidget must have a metrics array with 1-%d entries.", maxWidgetMetrics)
	case len(spec.Metrics) > maxWidgetMetrics:
		return nil, widgetErr("The MetricWidget has %d metrics, the most allowed is %d.", len(spec.Metrics), maxWidgetMetrics)
	}

	switch spec.View {
	case "", "timeSeries", "bar", "pie":
	default:
		return nil, widgetErr("Invalid view '%s'. Valid values are timeSeries, bar and pie.", spec.View)
	}

	return &spec, nil
}

func widgetSize(spec *widgetSpec) (width, height int, err error) {
	width, height = defaultWidgetW, defaultWidgetH

	for _, d := range []struct {
		name string
		in   *int
		out  *int
	}{{"width", spec.Width, &width}, {"height", spec.Height, &height}} {
		if d.in == nil {
			continue
		}

		if *d.in < minWidgetSize || *d.in > maxWidgetSize {
			return 0, 0, widgetErr("The %s %d is not valid. Valid values are %d-%d.", d.name, *d.in, minWidgetSize, maxWidgetSize)
		}

		*d.out = *d.in
	}

	return width, height, nil
}

// widgetQueries turns the metrics rows into GetMetricData queries.
func (h *Handler) widgetQueries(spec *widgetSpec) ([]metricDataQueryCBR, error) {
	defStat := spec.Stat
	if defStat == "" {
		defStat = defaultWidgetStat
	}

	defPeriod := spec.Period
	if defPeriod == 0 {
		defPeriod = defaultWidgetPer
	}

	if err := h.checkWidgetPeriod("period", defPeriod); err != nil {
		return nil, err
	}

	rows, err := decodeWidgetRows(spec.Metrics)
	if err != nil {
		return nil, err
	}

	ids, err := widgetIDs(rows)
	if err != nil {
		return nil, err
	}

	out := make([]metricDataQueryCBR, 0, len(rows))

	for i := range rows {
		q, err := h.widgetQuery(&rows[i], ids[i], i+1, defStat, defPeriod)
		if err != nil {
			return nil, err
		}

		out = append(out, q)
	}

	return out, nil
}

// widgetQuery builds the query of one row. n is the row number for messages.
func (h *Handler) widgetQuery(row *widgetRow, id string, n int, defStat string, defPeriod int) (metricDataQueryCBR, error) {
	o := &row.opts
	q := metricDataQueryCBR{ID: id, Label: o.Label, ReturnData: o.Visible, Expression: o.Expression}

	if o.Expression != "" {
		return q, nil
	}

	stat, period := defStat, defPeriod
	if o.Stat != "" {
		stat = o.Stat
	}

	if o.Period != 0 {
		period = o.Period
		if err := h.checkWidgetPeriod("metrics row "+strconv.Itoa(n)+" period", period); err != nil {
			return q, err
		}
	}

	q.MetricStat = &metricStatCBR{Metric: row.metric(), Period: period, Stat: stat}

	return q, nil
}

func (h *Handler) checkWidgetPeriod(param string, period int) error {
	if v, ok := h.monitoring.(periodValidator); ok {
		if err := v.ValidatePeriod(param, period); err != nil {
			return invalidParameterError(err)
		}
	}

	return nil
}

func decodeWidgetRows(metrics [][]json.RawMessage) ([]widgetRow, error) {
	rows := make([]widgetRow, 0, len(metrics))

	var prev []string

	for i, cells := range metrics {
		row, err := decodeWidgetRow(cells, prev)
		if err != nil {
			return nil, widgetErr("metrics row %d: %s", i+1, err.Error())
		}

		if len(row.names) > 0 {
			prev = row.names
		}

		rows = append(rows, row)
	}

	return rows, nil
}

// widgetIDs returns one id per row: the row's own id, or a generated one
// that no row uses.
func widgetIDs(rows []widgetRow) ([]string, error) {
	used := map[string]bool{}

	for i := range rows {
		id := rows[i].opts.ID
		if id == "" {
			continue
		}

		if used[id] {
			return nil, widgetErr("The id '%s' is used more than once.", id)
		}

		used[id] = true
	}

	ids := make([]string, len(rows))
	next := 1

	for i := range rows {
		ids[i] = rows[i].opts.ID

		for ids[i] == "" {
			cand := "w" + strconv.Itoa(next)
			next++

			if !used[cand] {
				ids[i], used[cand] = cand, true
			}
		}
	}

	return ids, nil
}

// widgetRow is one decoded metrics row. names holds the string cells, which a
// "." in the next row inherits from.
type widgetRow struct {
	names []string
	opts  widgetOptions
}

func (r *widgetRow) metric() metricCBRRef {
	ref := metricCBRRef{Namespace: r.names[0], MetricName: r.names[1]}

	for i := 2; i+1 < len(r.names); i += 2 {
		ref.Dimensions = append(ref.Dimensions, dimensionCBR{Name: r.names[i], Value: r.names[i+1]})
	}

	return ref
}

// rowError is a bad metrics row. The caller adds the row number.
type rowError string

func (e rowError) Error() string { return string(e) }

func decodeWidgetRow(cells []json.RawMessage, prev []string) (widgetRow, error) {
	var row widgetRow

	for i, c := range cells {
		c = bytes.TrimSpace(c)

		if len(c) > 0 && c[0] == '{' {
			if i != len(cells)-1 {
				return row, rowError("the options object must be the last entry")
			}

			if err := json.Unmarshal(c, &row.opts); err != nil {
				return row, rowError("invalid options object: " + err.Error())
			}

			continue
		}

		s, err := widgetCell(c, i, prev)
		if err != nil {
			return row, err
		}

		row.names = append(row.names, s)
	}

	err := row.check()

	return row, err
}

// widgetCell reads one string entry. A "." repeats the entry at the same
// position of the previous row.
func widgetCell(c json.RawMessage, i int, prev []string) (string, error) {
	var s string
	if err := json.Unmarshal(c, &s); err != nil {
		return "", rowError("entry " + strconv.Itoa(i+1) + " must be a string")
	}

	if s != "." {
		return s, nil
	}

	if i >= len(prev) {
		return "", rowError("entry " + strconv.Itoa(i+1) + " is '.' but the previous row has no entry there")
	}

	return prev[i], nil
}

func (r *widgetRow) check() error {
	if r.opts.Expression != "" {
		if len(r.names) > 0 {
			return rowError("an expression row has no metric entries")
		}

		return nil
	}

	if len(r.names) < 2 || len(r.names)%2 != 0 {
		return rowError("a metric needs a namespace, a name and whole dimension name and value pairs")
	}

	return nil
}
