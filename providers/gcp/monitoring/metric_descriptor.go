package monitoring

import (
	"maps"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

const (
	kindGauge      = "GAUGE"
	kindDelta      = "DELTA"
	kindCumulative = "CUMULATIVE"

	typeDouble       = "DOUBLE"
	typeInt64        = "INT64"
	typeBool         = "BOOL"
	typeString       = "STRING"
	typeDistribution = "DISTRIBUTION"

	maxLabels     = 30
	maxLabelKey   = 100
	maxLabelValue = 1024
)

// userMetric reports whether users may define and write the metric type.
func userMetric(mtype string) bool {
	for _, p := range []string{"custom.googleapis.com/", "workload.googleapis.com/", "external.googleapis.com/",
		"prometheus.googleapis.com/"} {
		if rest, ok := strings.CutPrefix(mtype, p); ok && rest != "" {
			return true
		}
	}

	return false
}

func descriptorName(project, mtype string) string {
	return projectsPrefix + project + "/" + driver.GCPMetricDescriptors + "/" + mtype
}

func (m *Mock) createDescriptorLocked(parent string, doc map[string]any) (map[string]any, error) {
	const field = "metric_descriptor"

	mtype := str(doc, fieldType)
	if !userMetric(mtype) {
		return nil, invalidField(field+".type",
			"%q must start with custom.googleapis.com/, workload.googleapis.com/ or external.googleapis.com/.", mtype)
	}

	if !slices.Contains([]string{kindGauge, kindDelta, kindCumulative}, str(doc, fieldMetricKind)) {
		return nil, invalidField(field+".metric_kind", "a metric kind must be specified.")
	}

	if !slices.Contains([]string{typeDouble, typeInt64, typeBool, typeString, typeDistribution}, str(doc, fieldValueType)) {
		return nil, invalidField(field+".value_type", "a value type must be specified.")
	}

	name := descriptorName(projectOf(parent), mtype)

	cur, exists := m.resources.Get(name)
	if exists && (str(cur.Doc, fieldMetricKind) != str(doc, fieldMetricKind) || str(cur.Doc, fieldValueType) != str(doc, fieldValueType)) {
		return nil, invalidField(field, "the metric kind and value type of %s cannot be changed.", mtype)
	}

	if err := setLabels(doc, cur); err != nil {
		return nil, err
	}

	doc[fieldName] = name
	_, seq := nextID()
	m.resources.Set(name, &resource{Kind: driver.GCPMetricDescriptors, Parent: parent, Seq: seq, Doc: doc})

	return cloneDoc(doc), nil
}

// setLabels fills in the labels of a new version of a descriptor. Creating an
// existing descriptor, cur, again updates its labels or adds to them, but never
// removes one.
func setLabels(doc map[string]any, cur *resource) error {
	var labels []any
	if cur != nil {
		labels = list(cloneDoc(cur.Doc), fieldLabels)
	}

	for _, l := range list(doc, fieldLabels) {
		label, ok := l.(map[string]any)
		if ok {
			setDefault(label, fieldValueType, typeString)
		}

		i := slices.IndexFunc(labels, func(have any) bool {
			known, _ := have.(map[string]any)

			return str(known, "key") == str(label, "key")
		})
		if i < 0 {
			labels = append(labels, l)
		} else {
			labels[i] = l
		}
	}

	if len(labels) > maxLabels {
		return invalidField("metric_descriptor.labels", "at most %d labels are allowed.", maxLabels)
	}

	if len(labels) > 0 {
		doc[fieldLabels] = labels
	}

	return nil
}

func (m *Mock) getDescriptorLocked(name string) (map[string]any, error) {
	if r, ok := m.lookupLocked(driver.GCPMetricDescriptors, name); ok {
		return cloneDoc(r.Doc), nil
	}

	mtype := descriptorType(name)

	if d, ok := m.builtinDescriptors(projectOf(name))[mtype]; ok {
		return d, nil
	}

	return nil, cerrors.Newf(cerrors.NotFound, "Could not find descriptor for metric %q.", mtype)
}

func descriptorType(name string) string {
	_, mtype, _ := strings.Cut(name, "/"+driver.GCPMetricDescriptors+"/")

	return mtype
}

func (m *Mock) listDescriptorsLocked(parent string, filter *filterExpr) ([]map[string]any, error) {
	project := projectOf(parent)
	byType := m.builtinDescriptors(project)

	for _, d := range m.listLocked(driver.GCPMetricDescriptors, parent) {
		byType[str(d, fieldType)] = d
	}

	var out []map[string]any

	for _, t := range slices.Sorted(maps.Keys(byType)) {
		for _, c := range filter.clauses() {
			if c.key != keyMetricType {
				return nil, unsupportedFilterField(c.key)
			}
		}

		if filter.matches(func(c *clause) bool { return c.matches(t) }) {
			out = append(out, byType[t])
		}
	}

	return out, nil
}

// builtinDescriptors describes the metrics other emulated services have
// written for project.
func (m *Mock) builtinDescriptors(project string) map[string]map[string]any {
	out := map[string]map[string]any{}
	labels := map[string]map[string]bool{}

	m.mu.RLock()
	defer m.mu.RUnlock()

	for key, data := range m.metrics {
		mtype := key.Namespace + "/" + key.MetricName

		for i := range data {
			s := m.seriesOf(mtype, &data[i])
			if s.project != project {
				continue
			}

			if out[mtype] == nil {
				out[mtype] = map[string]any{
					fieldName: descriptorName(project, mtype), fieldType: mtype,
					fieldMetricKind: s.metricKind, fieldValueType: s.valueType,
				}
				labels[mtype] = map[string]bool{}

				if data[i].Unit != "" {
					out[mtype]["unit"] = data[i].Unit
				}
			}

			for k := range s.metricLabels {
				labels[mtype][k] = true
			}
		}
	}

	for mtype, set := range labels {
		if ls := labelDescriptors(slices.Sorted(maps.Keys(set))); len(ls) > 0 {
			out[mtype][fieldLabels] = ls
		}
	}

	return out
}

func labelDescriptors(keys []string) []any {
	out := make([]any, 0, len(keys))
	for _, k := range keys {
		out = append(out, map[string]any{"key": k, fieldValueType: typeString})
	}

	return out
}

func (m *Mock) deleteDescriptorLocked(name string) error {
	mtype := descriptorType(name)
	if mtype != "" && !userMetric(mtype) {
		return cerrors.Newf(cerrors.InvalidArgument, "Cannot delete the built-in metric descriptor %q.", mtype)
	}

	if _, ok := m.lookupLocked(driver.GCPMetricDescriptors, name); !ok {
		return cerrors.Newf(cerrors.NotFound, "Could not find descriptor for metric %q.", mtype)
	}

	m.resources.Delete(name)
	m.dropSeries(projectOf(name), mtype)

	return nil
}

// dropSeries removes a deleted metric's data from one project.
func (m *Mock) dropSeries(project, mtype string) {
	ns, metric := splitMetricType(mtype)
	key := metricKey{Namespace: ns, MetricName: metric}

	m.mu.Lock()
	defer m.mu.Unlock()

	delete(m.latest, key)

	data := m.metrics[key]
	kept := data[:0:0]

	for i := range data {
		if m.seriesOf(mtype, &data[i]).project != project {
			kept = append(kept, data[i])
		}
	}

	if len(kept) == 0 {
		delete(m.metrics, key)

		return
	}

	m.metrics[key] = kept
}
