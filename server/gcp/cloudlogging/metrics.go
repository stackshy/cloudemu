package cloudlogging

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
)

// userMetricPrefix is the metric type prefix of log-based metrics.
const userMetricPrefix = "logging.googleapis.com/user/"

type metricDescriptorJSON struct {
	Name        string            `json:"name,omitempty"`
	Type        string            `json:"type,omitempty"`
	MetricKind  string            `json:"metricKind,omitempty"`
	ValueType   string            `json:"valueType,omitempty"`
	Unit        string            `json:"unit,omitempty"`
	DisplayName string            `json:"displayName,omitempty"`
	Labels      []metricLabelJSON `json:"labels,omitempty"`
}

type metricLabelJSON struct {
	Key         string `json:"key"`
	ValueType   string `json:"valueType,omitempty"`
	Description string `json:"description,omitempty"`
}

type bucketOptionsJSON struct {
	LinearBuckets      *linearJSON      `json:"linearBuckets,omitempty"`
	ExponentialBuckets *exponentialJSON `json:"exponentialBuckets,omitempty"`
	ExplicitBuckets    *explicitJSON    `json:"explicitBuckets,omitempty"`
}

type linearJSON struct {
	NumFiniteBuckets int     `json:"numFiniteBuckets"`
	Width            float64 `json:"width"`
	Offset           float64 `json:"offset"`
}

type exponentialJSON struct {
	NumFiniteBuckets int     `json:"numFiniteBuckets"`
	GrowthFactor     float64 `json:"growthFactor"`
	Scale            float64 `json:"scale"`
}

type explicitJSON struct {
	Bounds []float64 `json:"bounds"`
}

// logMetricJSON is the Cloud Logging LogMetric resource.
type logMetricJSON struct {
	Name             string                `json:"name,omitempty"`
	ResourceName     string                `json:"resourceName,omitempty"`
	Description      string                `json:"description,omitempty"`
	Filter           string                `json:"filter,omitempty"`
	Disabled         bool                  `json:"disabled,omitempty"`
	BucketName       string                `json:"bucketName,omitempty"`
	ValueExtractor   string                `json:"valueExtractor,omitempty"`
	LabelExtractors  map[string]string     `json:"labelExtractors,omitempty"`
	BucketOptions    *bucketOptionsJSON    `json:"bucketOptions,omitempty"`
	MetricDescriptor *metricDescriptorJSON `json:"metricDescriptor,omitempty"`
	CreateTime       string                `json:"createTime,omitempty"`
	UpdateTime       string                `json:"updateTime,omitempty"`
}

func (b *bucketOptionsJSON) toDriver() *logdriver.MetricBucketOptions {
	if b == nil {
		return nil
	}

	out := &logdriver.MetricBucketOptions{
		Linear:      (*logdriver.LinearBuckets)(b.LinearBuckets),
		Exponential: (*logdriver.ExponentialBuckets)(b.ExponentialBuckets),
	}
	if b.ExplicitBuckets != nil {
		out.Explicit = &logdriver.ExplicitBuckets{Bounds: b.ExplicitBuckets.Bounds}
	}

	return out
}

func toBucketOptionsJSON(b *logdriver.MetricBucketOptions) *bucketOptionsJSON {
	if b == nil {
		return nil
	}

	out := &bucketOptionsJSON{
		LinearBuckets:      (*linearJSON)(b.Linear),
		ExponentialBuckets: (*exponentialJSON)(b.Exponential),
	}
	if b.Explicit != nil {
		out.ExplicitBuckets = &explicitJSON{Bounds: b.Explicit.Bounds}
	}

	return out
}

func (b *logMetricJSON) toDriver() *logdriver.LogBasedMetric {
	m := &logdriver.LogBasedMetric{
		Name: b.Name, Description: b.Description, Filter: b.Filter, ValueExtractor: b.ValueExtractor,
		Disabled: b.Disabled, BucketName: b.BucketName, LabelExtractors: b.LabelExtractors,
		BucketOptions: b.BucketOptions.toDriver(),
	}

	if d := b.MetricDescriptor; d != nil {
		m.MetricKind, m.ValueType, m.Unit, m.DisplayName = d.MetricKind, d.ValueType, d.Unit, d.DisplayName
		for _, l := range d.Labels {
			m.Labels = append(m.Labels, logdriver.MetricLabel(l))
		}
	}

	return m
}

func metricConverter(project string) func(*logdriver.LogBasedMetric) logMetricJSON {
	return func(m *logdriver.LogBasedMetric) logMetricJSON {
		desc := &metricDescriptorJSON{
			Name:       projectsSeg + "/" + project + "/metricDescriptors/" + userMetricPrefix + m.Name,
			Type:       userMetricPrefix + m.Name,
			MetricKind: m.MetricKind, ValueType: m.ValueType, Unit: m.Unit, DisplayName: m.DisplayName,
		}
		for _, l := range m.Labels {
			desc.Labels = append(desc.Labels, metricLabelJSON(l))
		}

		return logMetricJSON{
			Name: m.Name, ResourceName: projectsSeg + "/" + project + "/metrics/" + m.Name,
			Description: m.Description, Filter: m.Filter, Disabled: m.Disabled, BucketName: m.BucketName,
			ValueExtractor: m.ValueExtractor, LabelExtractors: m.LabelExtractors,
			BucketOptions: toBucketOptionsJSON(m.BucketOptions), MetricDescriptor: desc,
			CreateTime: formatTime(m.CreatedAt), UpdateTime: formatTime(m.UpdatedAt),
		}
	}
}

func serveMetrics(w http.ResponseWriter, r *http.Request, gcp logdriver.GCPLogging, rt *route) {
	convert := metricConverter(rt.parent)
	// save creates or replaces a metric from the body.
	save := func(write func(body *logMetricJSON) (*logdriver.LogBasedMetric, error)) func() {
		return func() {
			var body logMetricJSON
			if gcprest.DecodeJSON(w, r, &body) {
				m, err := write(&body)
				respond(w, m, err, convert)
			}
		}
	}
	update := save(func(body *logMetricJSON) (*logdriver.LogBasedMetric, error) {
		metric := body.toDriver()
		metric.UpdateID = rt.id

		return gcp.UpdateLogMetric(r.Context(), rt.parent, metric)
	})

	crud{
		list: func() {
			metrics, err := gcp.ListLogMetrics(r.Context(), rt.parent)
			respondList(w, r, "metrics", metrics, err, convert)
		},
		create: save(func(body *logMetricJSON) (*logdriver.LogBasedMetric, error) {
			return gcp.CreateLogMetric(r.Context(), rt.parent, body.toDriver())
		}),
		get: func() {
			m, err := gcp.GetLogMetric(r.Context(), rt.parent, rt.id)
			respond(w, m, err, convert)
		},
		patch:  update,
		put:    update,
		remove: func() { respondEmpty(w, gcp.DeleteLogMetric(r.Context(), rt.parent, rt.id)) },
	}.serve(w, r, rt.id)
}
