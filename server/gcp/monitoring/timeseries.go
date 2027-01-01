package monitoring

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/monitoring/protoduration"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

const (
	viewFull    = "FULL"
	viewHeaders = "HEADERS"
)

// serveTimeSeries routes /v3/projects/{p}/timeSeries (list on GET, ingest on POST).
func serveTimeSeries(w http.ResponseWriter, r *http.Request, gcp mondriver.GCPMonitoring, rt route) {
	_, project, _ := strings.Cut(rt.parent, "/")

	switch {
	case rt.id != "":
		writeError(w, http.StatusNotFound, statusMissing, "unknown path")
	case r.Method == http.MethodGet:
		listTimeSeries(w, r, gcp, project)
	case r.Method == http.MethodPost:
		createTimeSeries(w, r, gcp, project)
	default:
		methodNotAllowed(w)
	}
}

func createTimeSeries(w http.ResponseWriter, r *http.Request, gcp mondriver.GCPMonitoring, project string) {
	var body createTimeSeriesRequest
	if !decodeBody(w, r, &body) {
		return
	}

	series := make([]mondriver.GCPTimeSeries, len(body.TimeSeries))

	for i := range body.TimeSeries {
		s, err := toDriverSeries(&body.TimeSeries[i])
		if err != nil {
			writeError(w, http.StatusBadRequest, statusInvalid,
				"Field timeSeries["+strconv.Itoa(i)+"] had an invalid value: "+err.Error())

			return
		}

		series[i] = s
	}

	if err := gcp.GCPWriteTimeSeries(r.Context(), project, series); err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{})
}

func listTimeSeries(w http.ResponseWriter, r *http.Request, gcp mondriver.GCPMonitoring, project string) {
	q := r.URL.Query()
	view := q.Get("view")

	query, err := seriesQuery(q, project)
	if err != nil {
		writeError(w, http.StatusBadRequest, statusInvalid, err.Error())
		return
	}

	series, err := gcp.GCPListTimeSeries(r.Context(), query)
	if err != nil {
		writeErr(w, err)
		return
	}

	out := listTimeSeriesResponse{}

	var ok bool

	if view == viewHeaders {
		for i := range series {
			series[i].Points = nil
		}

		series, out.NextPageToken, ok = pageOf(w, r, series, func(s mondriver.GCPTimeSeries) []string { return []string{s.Key()} })
	} else {
		series, out.NextPageToken, ok = pagePoints(w, r, series)
	}

	if !ok {
		return
	}

	for i := range series {
		out.TimeSeries = append(out.TimeSeries, toWireSeries(&series[i]))
	}

	writeJSON(w, http.StatusOK, out)
}

// pagePoints pages a FULL view, where pageSize counts points across series.
func pagePoints(
	w http.ResponseWriter, r *http.Request, series []mondriver.GCPTimeSeries,
) (page []mondriver.GCPTimeSeries, next string, ok bool) {
	type ref struct{ series, point, same int } // same counts the points before it with its end time

	var refs []ref

	for i := range series {
		for j := range series[i].Points {
			c := ref{series: i, point: j}
			if j > 0 && series[i].Points[j-1].EndTime.Equal(series[i].Points[j].EndTime) {
				c.same = refs[len(refs)-1].same + 1
			}

			refs = append(refs, c)
		}
	}

	cut, next, ok := pageOf(w, r, refs, func(c ref) []string {
		s := &series[c.series]

		return []string{ // newest point first
			s.Key(), pagination.IntPosition(^s.Points[c.point].EndTime.UnixNano()), pagination.IntPosition(int64(c.same)),
		}
	})
	if !ok {
		return nil, "", false
	}

	last := -1

	for _, c := range cut {
		if c.series != last {
			s := series[c.series]
			s.Points = nil
			page = append(page, s)
			last = c.series
		}

		p := &page[len(page)-1]
		p.Points = append(p.Points, series[c.series].Points[c.point])
	}

	return page, next, true
}

func seriesQuery(q url.Values, project string) (*mondriver.GCPTimeSeriesQuery, error) {
	if view := q.Get("view"); view != "" && view != viewFull && view != viewHeaders {
		return nil, fieldError("view", view)
	}

	if order := q.Get("orderBy"); order != "" {
		return nil, fieldError("order_by", order)
	}

	out := &mondriver.GCPTimeSeriesQuery{Project: project, Filter: q.Get("filter")}

	var err error

	if out.StartTime, err = parseTime("interval.start_time", q.Get("interval.startTime")); err != nil {
		return nil, err
	}

	if out.EndTime, err = parseTime("interval.end_time", q.Get("interval.endTime")); err != nil {
		return nil, err
	}

	if out.Aggregation, err = aggregationParam(q, "aggregation."); err != nil {
		return nil, err
	}

	out.Secondary, err = aggregationParam(q, "secondaryAggregation.")

	return out, err
}

func aggregationParam(q url.Values, prefix string) (*mondriver.GCPAggregation, error) {
	agg := &mondriver.GCPAggregation{
		PerSeriesAligner:   q.Get(prefix + "perSeriesAligner"),
		CrossSeriesReducer: q.Get(prefix + "crossSeriesReducer"),
		GroupByFields:      q[prefix+"groupByFields"],
	}
	period := q.Get(prefix + "alignmentPeriod")

	if period == "" && agg.PerSeriesAligner == "" && agg.CrossSeriesReducer == "" {
		return nil, nil
	}

	if period != "" {
		d, ok := protoduration.Parse(period)
		if !ok {
			return nil, fieldError(prefix+"alignmentPeriod", period)
		}

		agg.AlignmentPeriod = d
	}

	return agg, nil
}
