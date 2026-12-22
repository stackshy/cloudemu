package kubernetes

import (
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

// Field selector labels every kind supports.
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

// kindFields returns the field selector labels, beyond metadata.name and
// metadata.namespace, that the apiserver supports for a resource.
//
//nolint:gocyclo // flat per-resource table; one arm per kind.
func kindFields(gr schema.GroupResource) map[string]selectableField {
	switch gr.String() {
	case resourcePods:
		out := fieldsAt("spec.nodeName", "spec.serviceAccountName", "status.phase", "status.podIP", "status.nominatedNodeName")
		out["spec.restartPolicy"] = fieldDefault("spec.restartPolicy", "Always")
		out["spec.schedulerName"] = fieldDefault("spec.schedulerName", "default-scheduler")
		out["spec.hostNetwork"] = fieldDefault("spec.hostNetwork", "false")

		return out
	case "events":
		out := fieldsAt("involvedObject.kind", "involvedObject.namespace", "involvedObject.name", "involvedObject.uid",
			"involvedObject.apiVersion", "involvedObject.resourceVersion", "involvedObject.fieldPath",
			"reason", "reportingComponent", "type")
		out["source"] = fieldAt("source.component", "reportingComponent")

		return out
	case "secrets":
		return map[string]selectableField{"type": fieldDefault("type", "Opaque")}
	case "namespaces":
		return map[string]selectableField{"status.phase": fieldDefault("status.phase", "Active")}
	case "nodes":
		return map[string]selectableField{"spec.unschedulable": fieldDefault("spec.unschedulable", "false")}
	case "replicationcontrollers", "replicasets.apps":
		return map[string]selectableField{"status.replicas": fieldDefault("status.replicas", "0")}
	case "jobs.batch":
		return map[string]selectableField{"status.successful": fieldDefault("status.succeeded", "0")}
	case "services":
		return fieldsAt("spec.clusterIP", "spec.type")
	case "certificatesigningrequests.certificates.k8s.io":
		return fieldsAt("spec.signerName")
	default:
		return nil
	}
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

	labelSel, err := labels.Parse(q.Get("labelSelector"))
	if err != nil {
		return selection{}, err
	}

	fieldSel, err := fields.ParseSelector(q.Get("fieldSelector"))
	if err != nil {
		return selection{}, err
	}

	sel := selection{labels: labelSel, fields: fieldSel}

	if route := parseRoute(r.URL.Path); route != nil {
		sel.known = s.selectableFields(route)
	}

	for _, req := range fieldSel.Requirements() {
		if req.Field == fieldMetadataName || req.Field == fieldMetadataNamespace {
			continue
		}

		if _, ok := sel.known[req.Field]; !ok {
			return selection{}, fmt.Errorf("field label not supported: %s", req.Field)
		}
	}

	return sel, nil
}

// selectableFields is kindFields plus a custom resource's selectableFields.
func (s *ClusterState) selectableFields(route *Route) map[string]selectableField {
	st := s.reg.lookup(route)
	if st == nil || len(st.def.selectableFields) == 0 {
		return kindFields(schema.GroupResource{Group: route.APIGroup, Resource: route.Resource})
	}

	return fieldsAt(st.def.selectableFields...)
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

	set := fields.Set{fieldMetadataName: obj.GetName(), fieldMetadataNamespace: obj.GetNamespace()}

	var content map[string]any

	for _, req := range sel.fields.Requirements() {
		spec, ok := sel.known[req.Field]
		if !ok {
			continue
		}

		if content == nil {
			// A conversion failure leaves content empty, so every field reads
			// as its default.
			content, _ = runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
		}

		set[req.Field] = spec.value(content)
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
