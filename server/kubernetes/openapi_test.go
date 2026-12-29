package kubernetes_test

import (
	"encoding/json"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/openapi3"
	"k8s.io/client-go/rest"
)

// openAPIDoc is what kubectl reads of a v3 group document.
type openAPIDoc struct {
	Paths      map[string]map[string]json.RawMessage `json:"paths"`
	Components struct {
		Schemas map[string]openAPISchema `json:"schemas"`
	} `json:"components"`
}

type openAPISchema struct {
	Description string `json:"description"`
	Properties  map[string]struct {
		Description string `json:"description"`
	} `json:"properties"`
	AdditionalProperties bool                      `json:"additionalProperties"`
	Kinds                []schema.GroupVersionKind `json:"x-kubernetes-group-version-kind"`
}

// openAPIDocs reads the document of every group-version through client-go, as
// kubectl does, and checks that client-go can parse it.
func openAPIDocs(t *testing.T, dc *discovery.DiscoveryClient) map[schema.GroupVersion]openAPIDoc {
	t.Helper()

	client := dc.OpenAPIV3()

	paths, err := client.Paths()
	if err != nil {
		t.Fatalf("read the OpenAPI v3 root: %v", err)
	}

	docs := map[schema.GroupVersion]openAPIDoc{}

	for p, item := range paths {
		gv, err := schema.ParseGroupVersion(strings.TrimPrefix(strings.TrimPrefix(p, "apis/"), "api/"))
		if err != nil {
			t.Fatalf("path %s: %v", p, err)
		}

		if _, err := openapi3.NewRoot(client).GVSpec(gv); err != nil {
			t.Errorf("client-go cannot parse the document of %s: %v", gv, err)
		}

		raw, err := item.Schema(runtime.ContentTypeJSON)
		if err != nil {
			t.Fatalf("read the document of %s: %v", gv, err)
		}

		var doc openAPIDoc
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("decode the document of %s: %v", gv, err)
		}

		docs[gv] = doc
	}

	return docs
}

// operations lists "METHOD path kind" of every operation in docs.
func operations(t *testing.T, docs map[schema.GroupVersion]openAPIDoc) map[string]bool {
	t.Helper()

	out := map[string]bool{}

	for gv, doc := range docs {
		for p, item := range doc.Paths {
			for method, raw := range item {
				if method == "parameters" {
					continue
				}

				var op struct {
					Kind schema.GroupVersionKind `json:"x-kubernetes-group-version-kind"`
				}
				if err := json.Unmarshal(raw, &op); err != nil {
					t.Fatalf("%s %s: %v", method, p, err)
				}

				if op.Kind.GroupVersion() != gv {
					t.Errorf("%s %s names %s in the document of %s", method, p, op.Kind, gv)
				}

				out[method+" "+p+" "+op.Kind.Kind] = true
			}
		}
	}

	return out
}

// TestOpenAPIPathsCoverEveryServedKind compares the documents with discovery:
// each kind has an operation per verb it serves and a schema that names it, a
// CRD's kind too, and the documents hold nothing else.
func TestOpenAPIPathsCoverEveryServedKind(t *testing.T) {
	base, done := newFixture(t)
	defer done()

	createWidgetCRD(t, base)

	dc, err := discovery.NewDiscoveryClientForConfig(&rest.Config{Host: base})
	if err != nil {
		t.Fatal(err)
	}

	_, lists, err := dc.ServerGroupsAndResources()
	if err != nil {
		t.Fatalf("read discovery: %v", err)
	}

	docs := openAPIDocs(t, dc)
	got := operations(t, docs)
	// verb of discovery: HTTP method, and whether it addresses one object.
	verbs := map[string]struct {
		method string
		item   bool
	}{
		"list": {"get", false}, "create": {"post", false}, "deletecollection": {"delete", false},
		"get": {"get", true}, "update": {"put", true}, "patch": {"patch", true}, "delete": {"delete", true},
	}
	want := map[string]bool{}

	for _, list := range lists {
		gv, err := schema.ParseGroupVersion(list.GroupVersion)
		if err != nil {
			t.Fatal(err)
		}

		root := "/apis/" + list.GroupVersion + "/"
		if gv.Group == "" {
			root = "/api/" + gv.Version + "/"
		}

		for i := range list.APIResources {
			res := &list.APIResources[i]
			if strings.Contains(res.Name, "/") {
				continue
			}

			p := root + res.Name
			if res.Namespaced {
				p = root + "namespaces/{namespace}/" + res.Name
			}

			for _, verb := range res.Verbs {
				v, ok := verbs[verb]
				if !ok {
					continue // watch is a list
				}

				if v.item {
					want[v.method+" "+p+"/{name} "+res.Kind] = true
				} else {
					want[v.method+" "+p+" "+res.Kind] = true
				}
			}

			if !hasSchema(docs[gv], gv.WithKind(res.Kind)) {
				t.Errorf("no permissive schema with metadata names %s", gv.WithKind(res.Kind))
			}
		}
	}

	for op := range want {
		if !got[op] {
			t.Errorf("no operation %s", op)
		}
	}

	for op := range got {
		if !want[op] {
			t.Errorf("operation %s is not in discovery", op)
		}
	}

	if !want["get /apis/example.com/v1/namespaces/{namespace}/widgets/{name} Widget"] {
		t.Error("discovery has no Widget of the CRD")
	}
}

// hasSchema reports whether doc has a schema for gvk that accepts any field.
func hasSchema(doc openAPIDoc, gvk schema.GroupVersionKind) bool {
	for _, s := range doc.Components.Schemas {
		if len(s.Kinds) == 1 && s.Kinds[0] == gvk {
			return s.AdditionalProperties && s.Properties["kind"].Description != ""
		}
	}

	return false
}

// TestOpenAPISchemaDescriptions checks the text kubectl explain prints: that of
// k8s.io/api for a built-in kind, the common fields for a CRD's.
func TestOpenAPISchemaDescriptions(t *testing.T) {
	base, done := newFixture(t)
	defer done()

	createWidgetCRD(t, base)

	dc, err := discovery.NewDiscoveryClientForConfig(&rest.Config{Host: base})
	if err != nil {
		t.Fatal(err)
	}

	docs := openAPIDocs(t, dc)

	for _, tc := range []struct {
		gv          schema.GroupVersion
		key         string
		description string
		fields      []string
	}{
		{
			schema.GroupVersion{Group: "apps", Version: "v1"}, "io.k8s.api.apps.v1.Deployment",
			"Deployment enables declarative updates for Pods and ReplicaSets.",
			[]string{"apiVersion", "kind", "metadata", "spec", "status"},
		},
		{
			schema.GroupVersion{Version: "v1"}, "io.k8s.api.core.v1.ConfigMap",
			"ConfigMap holds configuration data for pods to consume.",
			[]string{"apiVersion", "binaryData", "data", "immutable", "kind", "metadata"},
		},
		{
			schema.GroupVersion{Group: "example.com", Version: "v1"}, "io.k8s.api.example.com.v1.Widget",
			"", []string{"apiVersion", "kind", "metadata", "spec", "status"},
		},
	} {
		s, ok := docs[tc.gv].Components.Schemas[tc.key]
		if !ok {
			t.Errorf("no schema %s", tc.key)
			continue
		}

		if s.Description != tc.description {
			t.Errorf("%s: description %q, want %q", tc.key, s.Description, tc.description)
		}

		if len(s.Properties) != len(tc.fields) {
			t.Errorf("%s: %d fields, want %v", tc.key, len(s.Properties), tc.fields)
		}

		for _, f := range tc.fields {
			if s.Properties[f].Description == "" {
				t.Errorf("%s: field %s has no description", tc.key, f)
			}
		}
	}
}
