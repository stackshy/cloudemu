package kubernetes

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// Field selector labels of object metadata.
const (
	fieldMetadataName      = "metadata.name"
	fieldMetadataNamespace = "metadata.namespace"
)

// selectableField says where a field selector label reads its value from an
// object. The first non-empty path wins; def is the value of an absent field,
// which covers booleans and counters dropped by omitempty.
type selectableField struct {
	paths []string
	def   string
}

func fieldAt(paths ...string) selectableField { return selectableField{paths: paths} }

func fieldDefault(path, def string) selectableField {
	return selectableField{paths: []string{path}, def: def}
}

// fieldsAt builds the table entry for labels that are their own path.
func fieldsAt(names ...string) map[string]selectableField {
	out := make(map[string]selectableField, len(names))
	for _, n := range names {
		out[n] = fieldAt(n)
	}

	return out
}

// Resources and field labels named by the selector rules.
const (
	resourceEvents    = "events"
	resourceSecrets   = "secrets"
	resourceServices  = "services"
	resourceEndpoints = "endpoints"
	fieldType         = "type"
	resourceRCs       = "replicationcontrollers"
)

// The apiserver words an unsupported field label differently per kind.
var (
	// errFieldNotSupported is the text of kinds with their own conversion func.
	errFieldNotSupported = errors.New("field label not supported")
	errNotJobField       = errors.New("not supported for Job")
	// errUnknownField is apimachinery's DefaultMetaV1FieldSelectorConversion.
	errUnknownField = errors.New(`is not a known field selector: only "metadata.name", "metadata.namespace"`)
)

// fieldRules are the field selector labels a resource accepts, and the error it
// answers for any other.
type fieldRules struct {
	fields map[string]selectableField
	reject func(label string) error
}

func rejectNotSupported(label string) error {
	return fmt.Errorf("%w: %s", errFieldNotSupported, label)
}

func rejectJobField(label string) error {
	return fmt.Errorf("field label %q %w", label, errNotJobField)
}

func rejectUnknownField(label string) error {
	return fmt.Errorf("%q %w", label, errUnknownField)
}

// withMeta adds metadata.name and metadata.namespace to m.
func withMeta(m map[string]selectableField) map[string]selectableField {
	m[fieldMetadataName] = fieldAt(fieldMetadataName)
	m[fieldMetadataNamespace] = fieldAt(fieldMetadataNamespace)

	return m
}

// kindRules mirrors the apiserver's field label conversion funcs
// (pkg/apis/{core,batch,certificates}/v1/conversion.go). A kind without one
// accepts only metadata.name and metadata.namespace.
func kindRules(gr schema.GroupResource) fieldRules {
	rules := fieldRules{reject: rejectNotSupported}

	switch gr.String() {
	case resourcePods:
		rules.fields = podFields()
	case resourceEvents:
		rules.fields = eventFields()
	case resourceSecrets:
		rules.fields = withMeta(map[string]selectableField{fieldType: fieldDefault(fieldType, "Opaque")})
	case resourceServices:
		rules.fields = withMeta(fieldsAt("spec.clusterIP", "spec.type"))
	case resourceRCs:
		rules.fields = withMeta(map[string]selectableField{"status.replicas": fieldDefault("status.replicas", "0")})
	case namespacesSegment:
		// No metadata.namespace: these kinds are cluster-scoped.
		rules.fields = fieldsAt(fieldMetadataName)
		rules.fields["status.phase"] = fieldDefault("status.phase", "Active")
	case metricsResourceNodes:
		rules.fields = fieldsAt(fieldMetadataName)
		rules.fields["spec.unschedulable"] = fieldDefault("spec.unschedulable", "false")
	case "certificatesigningrequests.certificates.k8s.io":
		rules.fields = fieldsAt(fieldMetadataName, "spec.signerName")
	case "jobs.batch":
		rules.fields = withMeta(map[string]selectableField{"status.successful": fieldDefault("status.succeeded", "0")})
		rules.reject = rejectJobField
	default:
		return fieldRules{fields: withMeta(map[string]selectableField{}), reject: rejectUnknownField}
	}

	return rules
}

func podFields() map[string]selectableField {
	out := withMeta(fieldsAt("spec.nodeName", "spec.serviceAccountName", "status.phase", "status.podIP", "status.nominatedNodeName"))
	out["spec.restartPolicy"] = fieldDefault("spec.restartPolicy", "Always")
	out["spec.schedulerName"] = fieldDefault("spec.schedulerName", "default-scheduler")
	out["spec.hostNetwork"] = fieldDefault("spec.hostNetwork", "false")
	// Old v1 clients send spec.host.
	out["spec.host"] = fieldAt("spec.nodeName")
	// The apiserver accepts status.podIPs but gives it no value, so it only
	// ever equals "".
	out["status.podIPs"] = fieldAt()

	return out
}

func eventFields() map[string]selectableField {
	out := withMeta(fieldsAt("involvedObject.kind", "involvedObject.namespace", "involvedObject.name", "involvedObject.uid",
		"involvedObject.apiVersion", "involvedObject.resourceVersion", "involvedObject.fieldPath",
		"reason", "reportingComponent", fieldType))
	out["source"] = fieldAt("source.component", "reportingComponent")

	return out
}

// selection is the parsed labelSelector and fieldSelector of a list, watch or
// deletecollection request.
type selection struct {
	labels labels.Selector
	fields fields.Selector
	known  map[string]selectableField
}

// parseSelection parses the request's selectors with the apiserver's own
// parsers. The error text is what a real apiserver puts in its 400 response.
func (s *ClusterState) parseSelection(r *http.Request) (selection, error) {
	q := r.URL.Query()

	return s.selectionFor(q.Get("labelSelector"), q.Get("fieldSelector"), parseRoute(r.URL.Path))
}

// selectionFor parses a label and a field selector for the kind at route
// (nil for none).
func (s *ClusterState) selectionFor(labelSelector, fieldSelector string, route *Route) (selection, error) {
	labelSel, err := labels.Parse(labelSelector)
	if err != nil {
		return selection{}, err
	}

	fieldSel, err := fields.ParseSelector(fieldSelector)
	if err != nil {
		return selection{}, err
	}

	sel := selection{labels: labelSel, fields: fieldSel}

	if fieldSel.Empty() {
		return sel, nil
	}

	rules := kindRules(schema.GroupResource{})
	if route != nil {
		rules = s.fieldRules(route)
	}

	for _, req := range fieldSel.Requirements() {
		if _, ok := rules.fields[req.Field]; !ok {
			return selection{}, rules.reject(req.Field)
		}
	}

	sel.known = rules.fields

	return sel, nil
}

// fieldRules is kindRules, or for a custom resource its selectableFields.
func (s *ClusterState) fieldRules(route *Route) fieldRules {
	st := s.reg.lookup(route)
	if st == nil || !st.def.custom {
		return kindRules(schema.GroupResource{Group: route.APIGroup, Resource: route.Resource})
	}

	return fieldRules{fields: withMeta(fieldsAt(st.def.selectableFields...)), reject: rejectNotSupported}
}

// empty reports whether the selection matches every object.
func (sel selection) empty() bool { return sel.labels.Empty() && sel.fields.Empty() }

// matches reports whether obj satisfies both selectors.
func (sel selection) matches(obj metav1.Object) bool {
	if !sel.labels.Matches(labels.Set(obj.GetLabels())) {
		return false
	}

	if sel.fields.Empty() {
		return true
	}

	set := fields.Set{}

	var content map[string]any

	for _, req := range sel.fields.Requirements() {
		switch req.Field {
		case fieldMetadataName:
			set[req.Field] = obj.GetName()
		case fieldMetadataNamespace:
			set[req.Field] = obj.GetNamespace()
		default:
			if content == nil {
				// A conversion failure leaves content empty, so every field
				// reads as its default.
				content, _ = runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
			}

			set[req.Field] = sel.known[req.Field].value(content)
		}
	}

	return sel.fields.Matches(set)
}

func (f selectableField) value(content map[string]any) string {
	for _, path := range f.paths {
		v, found, _ := unstructured.NestedFieldNoCopy(content, strings.Split(path, ".")...)
		if !found || v == nil {
			continue
		}

		if str := fmt.Sprint(v); str != "" {
			return str
		}
	}

	return f.def
}

// filterSelected returns the items matching sel, in order. T is any API type
// whose pointer is a metav1.Object.
func filterSelected[T any](items []T, sel selection) []T {
	keep := selectionFilter[T](sel)
	if keep == nil {
		return items
	}

	out := make([]T, 0, len(items))

	for i := range items {
		if keep(items[i]) {
			out = append(out, items[i])
		}
	}

	return out
}

// selectionFilter adapts sel to a predicate over T, or nil when sel matches
// everything.
func selectionFilter[T any](sel selection) func(T) bool {
	if sel.empty() {
		return nil
	}

	return func(item T) bool {
		obj, ok := any(&item).(metav1.Object)

		return ok && sel.matches(obj)
	}
}
