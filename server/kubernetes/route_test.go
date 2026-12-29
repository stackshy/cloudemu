package kubernetes

import (
	"reflect"
	"testing"
)

func TestParseRoute(t *testing.T) {
	tests := []struct {
		name string
		path string
		want *resourceRoute
	}{
		{
			name: "core_collection",
			path: "/api/v1/namespaces",
			want: &resourceRoute{APIGroup: "", APIVersion: "v1", Resource: "namespaces"},
		},
		{
			name: "core_item",
			path: "/api/v1/namespaces/demo",
			want: &resourceRoute{APIGroup: "", APIVersion: "v1", Resource: "namespaces", Name: "demo"},
		},
		{
			name: "core_namespaced_collection",
			path: "/api/v1/namespaces/demo/configmaps",
			want: &resourceRoute{APIGroup: "", APIVersion: "v1", Namespace: "demo", Resource: "configmaps"},
		},
		{
			name: "core_namespaced_item",
			path: "/api/v1/namespaces/demo/configmaps/settings",
			want: &resourceRoute{APIGroup: "", APIVersion: "v1", Namespace: "demo", Resource: "configmaps", Name: "settings"},
		},
		{
			name: "group_collection",
			path: "/apis/apps/v1/deployments",
			want: &resourceRoute{APIGroup: "apps", APIVersion: "v1", Resource: "deployments"},
		},
		{
			name: "group_namespaced_item",
			path: "/apis/apps/v1/namespaces/demo/deployments/web",
			want: &resourceRoute{APIGroup: "apps", APIVersion: "v1", Namespace: "demo", Resource: "deployments", Name: "web"},
		},
		{name: "empty", path: "/", want: nil},
		{name: "unknown_prefix", path: "/foo/v1/bar", want: nil},
		{name: "too_short_core", path: "/api", want: nil},
		{name: "too_short_group", path: "/apis/apps", want: nil},
		// Reaches parseCoreRoute() but parts after the "api" segment is just
		// the version, too short for fillResourceRoute, so parseCoreRoute
		// returns nil from its own early-return.
		{name: "core_version_only", path: "/api/v1", want: nil},
		// Reaches parseGroupRoute() but only carries group+version, no resource.
		{name: "group_version_only", path: "/apis/apps/v1", want: nil},
		{
			// A 3-segment cluster path is a subresource request in real k8s
			// (e.g. /api/v1/nodes/node-1/status); it parses to a subresource
			// route and the dispatcher 404s an unknown resource.
			name: "cluster_scoped_subresource",
			path: "/api/v1/nodes/node-1/status",
			want: &resourceRoute{APIGroup: "", APIVersion: "v1", Resource: "nodes", Name: "node-1", Subresource: "status"},
		},
		{
			name: "cluster_scoped_scale_subresource",
			path: "/apis/apps/v1/namespaces/demo/deployments/web/scale",
			want: &resourceRoute{APIGroup: "apps", APIVersion: "v1", Namespace: "demo", Resource: "deployments", Name: "web", Subresource: "scale"},
		},
		{
			name: "namespaced_item_missing_namespaces_segment",
			path: "/api/v1/notnamespaces/x/configmaps/y",
			want: nil,
		},
		{name: "trailing_garbage", path: "/api/v1/a/b/c/d/e", want: nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseRoute(tt.path)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("parseRoute(%q) = %+v, want %+v", tt.path, got, tt.want)
			}
		})
	}
}

func TestSplitPath(t *testing.T) {
	cases := map[string][]string{
		"":               nil,
		"/":              nil,
		"a":              {"a"},
		"/a/b/c":         {"a", "b", "c"},
		"a/b/c/":         {"a", "b", "c"},
		"///foo///bar//": {"foo", "", "", "bar"}, // Trim() strips outer slashes; inner repeated slashes survive as empty segments.
	}

	for in, want := range cases {
		t.Run(in, func(t *testing.T) {
			got := splitPath(in)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("splitPath(%q) = %v, want %v", in, got, want)
			}
		})
	}
}
