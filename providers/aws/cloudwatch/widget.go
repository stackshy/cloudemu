package cloudwatch

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// The default time range of a GetMetricWidgetImage widget: the last 3 hours.
const (
	defaultWidgetStart = "-PT3H"
	defaultWidgetEnd   = "-PT0H"
)

var widgetDuration = regexp.MustCompile(`^-?P(?:(\d+)W)?(?:(\d+)D)?(?:T(?:(\d+)H)?(?:(\d+)M)?(?:(\d+)S)?)?$`)

// WidgetRange resolves a metric widget's start and end, each an RFC 3339 time
// or an ISO 8601 duration back from now on the provider clock. An empty value
// takes the default; end must be after start.
func (m *Mock) WidgetRange(start, end string) (from, to time.Time, err error) {
	if start == "" {
		start = defaultWidgetStart
	}

	if end == "" {
		end = defaultWidgetEnd
	}

	now := m.opts.Clock.Now().UTC()

	if from, err = parseWidgetTime("start", start, now); err != nil {
		return from, to, err
	}

	if to, err = parseWidgetTime("end", end, now); err != nil {
		return from, to, err
	}

	if !to.After(from) {
		//nolint:revive // the CloudWatch message the client sees
		return from, to, errors.New(errors.InvalidArgument, "The end time must be after the start time.")
	}

	return from, to, nil
}

// parseWidgetTime reads an absolute RFC 3339 time or an ISO 8601 duration
// back from now, written with or without the leading minus.
func parseWidgetTime(name, v string, now time.Time) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
		return t.UTC(), nil
	}

	m := widgetDuration.FindStringSubmatch(v)
	if m == nil || v == "P" || strings.HasSuffix(v, "T") {
		return time.Time{}, errors.Newf(errors.InvalidArgument, "The %s value '%s' is not an ISO 8601 time or duration.", name, v)
	}

	unit := []time.Duration{7 * 24 * time.Hour, 24 * time.Hour, time.Hour, time.Minute, time.Second}

	var d time.Duration

	for i, u := range unit {
		if m[i+1] == "" {
			continue
		}

		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return time.Time{}, errors.Newf(errors.InvalidArgument, "The %s value '%s' is not valid.", name, v)
		}

		d += time.Duration(n) * u
	}

	return now.Add(-d), nil
}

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

func widgetErr(format string, a ...any) error {
	return refuse(reasonParameterValue, fmt.Sprintf(format, a...))
}

// MetricWidgetImage checks the widget, evaluates its metrics and draws them.
//
//cloudemu:name GetMetricData
func (m *Mock) MetricWidgetImage(ctx context.Context, req *driver.MetricWidgetRequest) ([]byte, error) {
	if err := checkWidgetRequest(req.Widget, req.Format, req.RawImage); err != nil {
		return nil, err
	}

	spec, err := parseWidget(req.Widget)
	if err != nil {
		return nil, err
	}

	width, height, err := widgetSize(spec)
	if err != nil {
		return nil, err
	}

	start, end, err := m.WidgetRange(spec.Start, spec.End)
	if err != nil {
		return nil, err
	}

	queries, err := m.widgetQueries(spec)
	if err != nil {
		return nil, err
	}

	series, err := m.runQueries(ctx, queries, start, end, false)
	if err != nil {
		return nil, err
	}

	lines := make([]plotSeries, 0, min(len(series), maxWidgetSeries))
	for i := range series[:min(len(series), maxWidgetSeries)] {
		lines = append(lines, plotSeries{times: series[i].Timestamps, values: series[i].Values})
	}

	return renderLineChart(width, height, start, end, lines, spec.YAxis.Left.Min, spec.YAxis.Left.Max), nil
}

func checkWidgetRequest(widget, format string, raw bool) error {
	if widget == "" {
		return refuse(reasonMissingParameter, "The parameter MetricWidget is required.")
	}

	if format != "" && format != formatPNG && (format != formatImagePNG || !raw) {
		return widgetErr("Invalid OutputFormat '%s'. Only PNG images are supported.", format)
	}

	if len(widget) > maxWidgetBytes {
		return widgetErr("The MetricWidget is larger than %d bytes.", maxWidgetBytes)
	}

	return nil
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
func (m *Mock) widgetQueries(spec *widgetSpec) ([]driver.MetricDataQuery, error) {
	defStat := spec.Stat
	if defStat == "" {
		defStat = defaultWidgetStat
	}

	defPeriod := spec.Period
	if defPeriod == 0 {
		defPeriod = defaultWidgetPer
	}

	if err := m.ValidatePeriod("period", defPeriod); err != nil {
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

	out := make([]driver.MetricDataQuery, 0, len(rows))

	for i := range rows {
		q, err := m.widgetQuery(&rows[i], ids[i], i+1, defStat, defPeriod)
		if err != nil {
			return nil, err
		}

		out = append(out, q)
	}

	return out, nil
}

// widgetQuery builds the query of one row. n is the row number for messages.
func (m *Mock) widgetQuery(row *widgetRow, id string, n int, defStat string, defPeriod int) (driver.MetricDataQuery, error) {
	o := &row.opts
	q := driver.MetricDataQuery{ID: id, Label: o.Label, ReturnData: o.Visible, Expression: o.Expression}

	if o.Expression != "" {
		return q, nil
	}

	stat, period := defStat, defPeriod
	if o.Stat != "" {
		stat = o.Stat
	}

	if o.Period != 0 {
		period = o.Period
		if err := m.ValidatePeriod("metrics row "+strconv.Itoa(n)+" period", period); err != nil {
			return q, err
		}
	}

	q.MetricStat = row.metric()
	q.MetricStat.Period, q.MetricStat.Stat = period, stat

	return q, nil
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

func (r *widgetRow) metric() *driver.MetricStat {
	ms := &driver.MetricStat{Namespace: r.names[0], MetricName: r.names[1]}

	for i := 2; i+1 < len(r.names); i += 2 {
		if ms.Dimensions == nil {
			ms.Dimensions = map[string]string{}
		}

		ms.Dimensions[r.names[i]] = r.names[i+1]
	}

	return ms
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

// plotSeries is one line of the chart.
type plotSeries struct {
	times  []time.Time
	values []float64
}

const (
	chartMargin   = 8
	chartGridRows = 4
	chartGridCols = 6
	chartDotSize  = 1
	flatPad       = 1.0
)

func chartBackground() color.RGBA { return color.RGBA{255, 255, 255, 255} }
func chartFrame() color.RGBA      { return color.RGBA{160, 160, 160, 255} }
func chartGrid() color.RGBA       { return color.RGBA{225, 225, 225, 255} }

func chartPalette(i int) color.RGBA {
	p := [...]color.RGBA{
		{31, 119, 180, 255}, {255, 127, 14, 255}, {44, 160, 44, 255}, {214, 39, 40, 255}, {148, 103, 189, 255},
		{140, 86, 75, 255}, {227, 119, 194, 255}, {127, 127, 127, 255}, {188, 189, 34, 255}, {23, 190, 207, 255},
	}

	return p[i%len(p)]
}

// renderLineChart draws every series as a line over [start, end]. It draws no
// text, whatever view the widget asked for.
func renderLineChart(width, height int, start, end time.Time, series []plotSeries, yMin, yMax *float64) []byte {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	fill(img, img.Bounds(), chartBackground())

	box := image.Rect(chartMargin, chartMargin, width-chartMargin, height-chartMargin)
	if box.Dx() > 1 && box.Dy() > 1 {
		drawFrame(img, box)

		lo, hi := yRange(series, yMin, yMax)
		span := end.Sub(start).Seconds()

		for i, s := range series {
			plotLine(img, box, s, start, span, lo, hi, chartPalette(i))
		}
	}

	var buf bytes.Buffer
	_ = png.Encode(&buf, img)

	return buf.Bytes()
}

func fill(img *image.RGBA, r image.Rectangle, c color.RGBA) {
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			img.SetRGBA(x, y, c)
		}
	}
}

func drawFrame(img *image.RGBA, box image.Rectangle) {
	for i := 1; i < chartGridRows; i++ {
		y := box.Min.Y + box.Dy()*i/chartGridRows
		for x := box.Min.X; x < box.Max.X; x++ {
			img.SetRGBA(x, y, chartGrid())
		}
	}

	for i := 1; i < chartGridCols; i++ {
		x := box.Min.X + box.Dx()*i/chartGridCols
		for y := box.Min.Y; y < box.Max.Y; y++ {
			img.SetRGBA(x, y, chartGrid())
		}
	}

	for x := box.Min.X; x < box.Max.X; x++ {
		img.SetRGBA(x, box.Min.Y, chartFrame())
		img.SetRGBA(x, box.Max.Y-1, chartFrame())
	}

	for y := box.Min.Y; y < box.Max.Y; y++ {
		img.SetRGBA(box.Min.X, y, chartFrame())
		img.SetRGBA(box.Max.X-1, y, chartFrame())
	}
}

func yRange(series []plotSeries, yMin, yMax *float64) (lo, hi float64) {
	lo, hi = math.Inf(1), math.Inf(-1)

	for _, s := range series {
		for _, v := range s.values {
			lo, hi = math.Min(lo, v), math.Max(hi, v)
		}
	}

	if math.IsInf(lo, 1) {
		lo, hi = 0, 1
	}

	if yMin != nil {
		lo = *yMin
	}

	if yMax != nil {
		hi = *yMax
	}

	if hi <= lo {
		lo, hi = lo-flatPad, lo+flatPad
	}

	return lo, hi
}

func plotLine(img *image.RGBA, box image.Rectangle, s plotSeries, start time.Time, span, lo, hi float64, c color.RGBA) {
	order := make([]int, len(s.times))
	for i := range order {
		order[i] = i
	}

	sortByTime(order, s.times)

	px, py, have := 0, 0, false

	for _, i := range order {
		fx := 0.0
		if span > 0 {
			fx = s.times[i].Sub(start).Seconds() / span
		}

		fy := (s.values[i] - lo) / (hi - lo)
		x := box.Min.X + int(math.Round(clamp01(fx)*float64(box.Dx()-1)))
		y := box.Max.Y - 1 - int(math.Round(clamp01(fy)*float64(box.Dy()-1)))

		if have {
			line(img, px, py, x, y, c)
		}

		dot(img, x, y, c)

		px, py, have = x, y, true
	}
}

func sortByTime(order []int, t []time.Time) {
	sort.SliceStable(order, func(i, j int) bool { return t[order[i]].Before(t[order[j]]) })
}

func clamp01(v float64) float64 { return math.Max(0, math.Min(1, v)) }

func dot(img *image.RGBA, x, y int, c color.RGBA) {
	b := img.Bounds()

	for dy := -chartDotSize; dy <= chartDotSize; dy++ {
		for dx := -chartDotSize; dx <= chartDotSize; dx++ {
			if p := image.Pt(x+dx, y+dy); p.In(b) {
				img.SetRGBA(p.X, p.Y, c)
			}
		}
	}
}

// line draws a Bresenham line.
func line(img *image.RGBA, x0, y0, x1, y1 int, c color.RGBA) {
	dx, dy := abs(x1-x0), -abs(y1-y0)
	sx, sy := sign(x1-x0), sign(y1-y0)
	e := dx + dy

	for {
		img.SetRGBA(x0, y0, c)

		if x0 == x1 && y0 == y1 {
			return
		}

		e2 := 2 * e
		if e2 >= dy {
			e += dy
			x0 += sx
		}

		if e2 <= dx {
			e += dx
			y0 += sy
		}
	}
}

func abs(v int) int {
	if v < 0 {
		return -v
	}

	return v
}

func sign(v int) int {
	switch {
	case v < 0:
		return -1
	case v > 0:
		return 1
	}

	return 0
}
