// archguard:path providers/aws/fixture
package monitor

import (
	"time"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/metricstore"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

type point struct {
	at    time.Time
	value float64
}

type points []point

type alarm struct {
	name      string
	threshold float64
	changed   time.Time
}

type Mock struct {
	store   *metricstore.Store
	byName  map[string][]mondriver.MetricDatum // want
	byID    *memstore.Store[*series]
	samples *memstore.Store[[]point] // want
	alarms  map[string]alarm
	last    mondriver.MetricDatum
}

type series struct {
	dims map[string]string
	data points // want
}

var recent []*mondriver.MetricDatum // want

func (m *Mock) PutMetricData(data []mondriver.MetricDatum) {
	batch := make([]mondriver.MetricDatum, 0, len(data))
	_ = batch
}
