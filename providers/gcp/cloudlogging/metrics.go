package cloudlogging

import (
	"cmp"
	"context"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
)

const (
	kindDelta        = "DELTA"
	typeBool         = "BOOL"
	typeInt64        = "INT64"
	typeString       = "STRING"
	typeDistribution = "DISTRIBUTION"

	// The unspecified enum values mean the same as an unset field.
	kindUnspecified      = "METRIC_KIND_UNSPECIFIED"
	valueTypeUnspecified = "VALUE_TYPE_UNSPECIFIED"

	maxMetricLabels = 10
)

var (
	metricNamePattern = regexp.MustCompile(`^[A-Za-z0-9_\-.+!*',()%][A-Za-z0-9_\-.,+!*'()%/]{0,99}$`)
	extractorPattern  = regexp.MustCompile(`^(EXTRACT|REGEXP_EXTRACT)\((?s:.+)\)$`)
)

// sorted returns a copy of every value under prefix, in key order.
func sorted[V any](s *memstore.Store[*V], prefix string, clone func(*V) V) []V {
	all := s.All()
	keys := make([]string, 0, len(all))

	for key := range all {
		if strings.HasPrefix(key, prefix) {
			keys = append(keys, key)
		}
	}

	sort.Strings(keys)

	out := make([]V, 0, len(keys))
	for _, key := range keys {
		out = append(out, clone(all[key]))
	}

	return out
}

func deref[V any](v *V) V { return *v }

func setDescriptorDefaults(mm *driver.LogBasedMetric) {
	if mm.MetricKind == "" || mm.MetricKind == kindUnspecified {
		mm.MetricKind = kindDelta
	}

	if mm.ValueType == "" || mm.ValueType == valueTypeUnspecified {
		mm.ValueType = typeInt64
	}

	if mm.Unit == "" {
		mm.Unit = "1"
	}
}

// normalizeMetric applies the descriptor defaults and validates a metric.
func normalizeMetric(mm *driver.LogBasedMetric) error {
	if !metricNamePattern.MatchString(mm.Name) {
		return errors.Newf(errors.InvalidArgument, "Invalid metric name: %q", mm.Name)
	}

	if mm.Filter == "" {
		return errors.New(errors.InvalidArgument, "metric filter is required")
	}

	if err := checkFilter(mm.Filter); err != nil {
		return err
	}

	setDescriptorDefaults(mm)

	if err := checkDescriptor(mm); err != nil {
		return err
	}

	if err := checkExtractors(mm); err != nil {
		return err
	}

	return checkDistribution(mm)
}

// checkDescriptor validates the enums of the metric descriptor. A user-defined
// log-based metric is a counter (DELTA, INT64) or a distribution (DELTA,
// DISTRIBUTION).
func checkDescriptor(mm *driver.LogBasedMetric) error {
	const path = "Invalid value at 'metric.metric_descriptor."

	if !slices.Contains([]string{kindDelta, "GAUGE", "CUMULATIVE"}, mm.MetricKind) {
		return errors.Newf(errors.InvalidArgument,
			path+"metric_kind' (type.googleapis.com/google.api.MetricDescriptor.MetricKind), %q", mm.MetricKind)
	}

	if !slices.Contains([]string{typeBool, typeInt64, "DOUBLE", typeString, typeDistribution, "MONEY"}, mm.ValueType) {
		return errors.Newf(errors.InvalidArgument,
			path+"value_type' (type.googleapis.com/google.api.MetricDescriptor.ValueType), %q", mm.ValueType)
	}

	if mm.MetricKind != kindDelta || mm.ValueType != typeInt64 && mm.ValueType != typeDistribution {
		return errors.Newf(errors.InvalidArgument,
			"A log-based metric cannot have metric_kind %s with value_type %s; use %s with %s or %s.",
			mm.MetricKind, mm.ValueType, kindDelta, typeInt64, typeDistribution)
	}

	for i, l := range mm.Labels {
		if !slices.Contains([]string{"", typeString, typeBool, typeInt64}, l.ValueType) {
			return errors.Newf(errors.InvalidArgument,
				path+"labels[%d].value_type' (type.googleapis.com/google.api.LabelDescriptor.ValueType), %q", i, l.ValueType)
		}
	}

	return nil
}

func checkExtractors(mm *driver.LogBasedMetric) error {
	if mm.ValueExtractor != "" && !extractorPattern.MatchString(mm.ValueExtractor) {
		return errors.Newf(errors.InvalidArgument, "Invalid value_extractor: %q", mm.ValueExtractor)
	}

	if len(mm.Labels) > maxMetricLabels {
		return errors.Newf(errors.InvalidArgument, "A log-based metric can have at most %d labels.", maxMetricLabels)
	}

	for key, ex := range mm.LabelExtractors {
		if !slices.ContainsFunc(mm.Labels, func(l driver.MetricLabel) bool { return l.Key == key }) {
			return errors.Newf(errors.InvalidArgument, "label_extractors has no matching label descriptor for %q.", key)
		}

		if !extractorPattern.MatchString(ex) {
			return errors.Newf(errors.InvalidArgument, "Invalid label extractor: %q", ex)
		}
	}

	for _, l := range mm.Labels {
		if mm.LabelExtractors[l.Key] == "" {
			return errors.Newf(errors.InvalidArgument, "label %q has no label extractor.", l.Key)
		}
	}

	return nil
}

func checkDistribution(mm *driver.LogBasedMetric) error {
	if mm.ValueType != typeDistribution {
		if mm.BucketOptions != nil {
			return errors.New(errors.InvalidArgument, "bucket_options is only valid for DISTRIBUTION metrics")
		}

		return nil
	}

	if mm.ValueExtractor == "" {
		return errors.New(errors.InvalidArgument, "value_extractor is required for DISTRIBUTION metrics")
	}

	if !validBuckets(mm.BucketOptions) {
		return errors.New(errors.InvalidArgument, "bucket_options must hold exactly one valid bucket layout")
	}

	return nil
}

// validBuckets reports whether exactly one layout is set and it is well formed.
func validBuckets(b *driver.MetricBucketOptions) bool {
	if b == nil {
		return false
	}

	set, valid := 0, 0
	count := func(present bool, ok func() bool) {
		if present {
			set++

			if ok() {
				valid++
			}
		}
	}

	count(b.Linear != nil, func() bool { return b.Linear.NumFiniteBuckets > 0 && b.Linear.Width > 0 })
	count(b.Exponential != nil, func() bool {
		return b.Exponential.NumFiniteBuckets > 0 && b.Exponential.GrowthFactor > 1 && b.Exponential.Scale > 0
	})
	count(b.Explicit != nil, func() bool { return increasing(b.Explicit.Bounds) })

	return set == 1 && valid == 1
}

func increasing(bounds []float64) bool {
	return len(bounds) > 0 && slices.IsSorted(bounds) && len(slices.Compact(slices.Clone(bounds))) == len(bounds)
}

// Keep descriptor labels private so editing a request or response cannot
// change a stored label before UpdateLogMetric compares it.
func cloneMetric(mm *driver.LogBasedMetric) driver.LogBasedMetric {
	out := *mm
	out.Labels = slices.Clone(mm.Labels)
	out.LabelExtractors = maps.Clone(mm.LabelExtractors)

	return out
}

// CreateLogMetric stores a new log-based metric.
func (m *Mock) CreateLogMetric(_ context.Context, project string, metric *driver.LogBasedMetric) (*driver.LogBasedMetric, error) {
	stored := cloneMetric(metric)
	if err := normalizeMetric(&stored); err != nil {
		return nil, err
	}

	stored.CreatedAt = m.opts.Clock.Now().UTC()
	stored.UpdatedAt = stored.CreatedAt

	if !m.metrics.SetIfAbsent(resourceKey(project, stored.Name), &stored) {
		return nil, errors.Newf(errors.AlreadyExists, "Metric %s already exists.", stored.Name)
	}

	result := cloneMetric(&stored)

	return &result, nil
}

func metricNotFound(name string) error {
	return errors.Newf(errors.NotFound, "Metric %s does not exist.", name)
}

// GetLogMetric returns a metric.
func (m *Mock) GetLogMetric(_ context.Context, project, name string) (*driver.LogBasedMetric, error) {
	mm, ok := m.metrics.Get(resourceKey(project, name))
	if !ok {
		return nil, metricNotFound(name)
	}

	result := cloneMetric(mm)

	return &result, nil
}

// ListLogMetrics lists a project's metrics in name order.
func (m *Mock) ListLogMetrics(_ context.Context, project string) ([]driver.LogBasedMetric, error) {
	return sorted(m.metrics, resourceKey(project, ""), cloneMetric), nil
}

// UpdateLogMetric replaces a metric, or creates it when it does not exist.
// The kind and value type of an existing metric are immutable.
func (m *Mock) UpdateLogMetric(ctx context.Context, project string, metric *driver.LogBasedMetric) (*driver.LogBasedMetric, error) {
	next := *metric
	if next.UpdateID != "" {
		if next.Name != "" && next.Name != next.UpdateID {
			return nil, errors.Newf(errors.InvalidArgument, "metric name %q must match metric ID %q", next.Name, next.UpdateID)
		}

		next.Name, next.UpdateID = next.UpdateID, ""
	}

	if err := normalizeMetric(&next); err != nil {
		return nil, err
	}

	for {
		updated, found, err := m.replaceMetric(project, &next)
		if found {
			return updated, err
		}

		// A concurrent call may create the metric first: replace that one.
		created, err := m.CreateLogMetric(ctx, project, &next)
		if !errors.IsAlreadyExists(err) {
			return created, err
		}
	}
}

// replaceMetric overwrites a stored metric with a normalized one. found is
// false when the metric does not exist.
func (m *Mock) replaceMetric(project string, metric *driver.LogBasedMetric) (updated *driver.LogBasedMetric, found bool, err error) {
	next := cloneMetric(metric)

	found, err = m.metrics.Mutate(resourceKey(project, metric.Name), func(stored **driver.LogBasedMetric) error {
		old := *stored
		if old.ValueType != next.ValueType || old.MetricKind != next.MetricKind {
			return errors.New(errors.InvalidArgument, "metric_kind and value_type cannot be changed")
		}

		if labelErr := checkLabelUpdate(old.Labels, next.Labels); labelErr != nil {
			return labelErr
		}

		next.CreatedAt = old.CreatedAt
		next.UpdatedAt = m.opts.Clock.Now().UTC()
		*stored = &next

		return nil
	})
	if !found || err != nil {
		return nil, found, err
	}

	result := cloneMetric(&next)

	return &result, true, nil
}

// A metric can gain labels and change their descriptions. Existing keys and
// types are fixed, with STRING the default for an omitted label type.
func checkLabelUpdate(old, next []driver.MetricLabel) error {
	for _, label := range old {
		i := slices.IndexFunc(next, func(l driver.MetricLabel) bool { return l.Key == label.Key })
		if i < 0 {
			return errors.Newf(errors.InvalidArgument, "metric label %q cannot be removed", label.Key)
		}

		if cmp.Or(next[i].ValueType, typeString) != cmp.Or(label.ValueType, typeString) {
			return errors.Newf(errors.InvalidArgument, "value_type of metric label %q cannot be changed", label.Key)
		}
	}

	return nil
}

// DeleteLogMetric removes a metric.
func (m *Mock) DeleteLogMetric(_ context.Context, project, name string) error {
	if !m.metrics.Delete(resourceKey(project, name)) {
		return metricNotFound(name)
	}

	return nil
}
