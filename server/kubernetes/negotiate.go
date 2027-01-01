package kubernetes

import (
	"net/http"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
)

// negotiateTable returns how the client wants to see the objects of kind as a
// meta.k8s.io Table (`Accept: application/json;as=Table;v=v1;g=meta.k8s.io`,
// which `kubectl get` sends), or nil when it asked for the objects.
func negotiateTable(r *http.Request, kind schema.GroupKind) *tableView {
	accept := r.Header.Get("Accept")
	if !acceptsTable(accept) {
		return nil
	}

	return &tableView{proj: projectorFor(kind), mode: includeObject(r.URL.Query().Get("includeObject"), accept)}
}

// present is the engine's answer the way the client asked for it: every object
// or list of a kind can be a Table, any other answer (a scale, a Status,
// metrics) is sent as it is.
func present(r *http.Request, res *k8s.Result) any {
	if res.Kind.Empty() {
		return res.Object
	}

	view := negotiateTable(r, res.Kind)
	if view == nil {
		return res.Object
	}

	if isList(res.Object) {
		return listTable(res.Object, view, res.At)
	}

	return objectTable(res.Object, view, res.At)
}

// isList tells a list from an object. A single Unstructured has the methods of
// a list too.
func isList(obj any) bool {
	if _, single := obj.(*unstructured.Unstructured); single {
		return false
	}

	_, list := obj.(metav1.ListInterface)

	return list
}

// acceptsTable reports whether an Accept header asks for a Table.
func acceptsTable(accept string) bool {
	for _, media := range strings.Split(accept, ",") {
		if !strings.Contains(media, "as=Table") {
			continue
		}

		if acceptParam(media, "g") == tableGroup || strings.Contains(media, tableGroup) {
			return true
		}
	}

	return false
}

// includeObject is the TableOptions.IncludeObject the client asked for. It may
// ride the Accept header params or the query string; default is Object (the
// full object embedded in each row), matching apiserver defaulting.
func includeObject(query, accept string) string {
	if query != "" {
		return query
	}

	for _, media := range strings.Split(accept, ",") {
		if v := acceptParam(media, "includeObject"); v != "" {
			return v
		}
	}

	return "Object"
}

// acceptParam extracts a `;key=value` parameter from one Accept media-type
// clause (trimming whitespace).
func acceptParam(media, key string) string {
	for _, part := range strings.Split(media, ";") {
		p := strings.TrimSpace(part)
		if k, v, ok := strings.Cut(p, "="); ok && strings.TrimSpace(k) == key {
			return strings.TrimSpace(v)
		}
	}

	return ""
}
