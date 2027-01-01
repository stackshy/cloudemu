package metricmath

import (
	"time"

	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// Input is one query list and what its evaluation reads. Band and Search may
// stay empty: a band then trains on the range only and SEARCH finds nothing.
type Input struct {
	Queries    []driver.MetricDataQuery
	Fetch      Fetcher
	Start, End time.Time
	Band       BandConfig
	Search     Searcher
}

// Evaluate resolves every entry of in that returns data. The result has one
// element per query, in query order, and is nil for an entry with
// ReturnData=false. An ANOMALY_DETECTION_BAND entry gives two series, the
// lower edge and then the upper edge. A metric or expression that several
// entries read is resolved once, so their series may share memory: they are
// read-only. The first fetch error ends the evaluation.
func Evaluate(in *Input) ([][]LabeledSeries, error) {
	e := New(in.Queries, in.Fetch).WithBand(in.Band).WithWindow(in.Start, in.End).WithSearch(in.Search)
	out := make([][]LabeledSeries, len(in.Queries))

	for i := range in.Queries {
		q := &in.Queries[i]
		if !ReturnsData(q) {
			continue
		}

		series, err := e.entrySeries(q.ID)
		if err != nil {
			return nil, err
		}

		out[i] = series
	}

	return out, nil
}

// entrySeries returns the series of one entry, two for a band.
func (e *Evaluator) entrySeries(id string) ([]LabeledSeries, error) {
	band, isBand, err := e.Band(id)
	if err != nil {
		return nil, err
	}

	if !isBand {
		return e.ResolveAll(id)
	}

	return []LabeledSeries{
		{Series: Series{Timestamps: band.Timestamps, Values: band.Lower}},
		{Series: Series{Timestamps: band.Timestamps, Values: band.Upper}},
	}, nil
}
