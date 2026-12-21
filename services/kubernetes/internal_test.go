// Internal tests for unexported helpers: route parsing, JSON-merge-patch
// semantics, resource-version bumping, and the wire-level status helpers
// that don't get hit by the external HTTP tests.

package kubernetes

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestParseRoute(t *testing.T) {
	tests := []struct {
		name string
		path string
		want *Route
	}{
		{
			name: "core_collection",
			path: "/api/v1/namespaces",
			want: &Route{APIGroup: "", APIVersion: "v1", Resource: "namespaces"},
		},
		{
			name: "core_item",
			path: "/api/v1/namespaces/demo",
			want: &Route{APIGroup: "", APIVersion: "v1", Resource: "namespaces", Name: "demo"},
		},
		{
			name: "core_namespaced_collection",
			path: "/api/v1/namespaces/demo/configmaps",
			want: &Route{APIGroup: "", APIVersion: "v1", Namespace: "demo", Resource: "configmaps"},
		},
		{
			name: "core_namespaced_item",
			path: "/api/v1/namespaces/demo/configmaps/settings",
			want: &Route{APIGroup: "", APIVersion: "v1", Namespace: "demo", Resource: "configmaps", Name: "settings"},
		},
		{
			name: "group_collection",
			path: "/apis/apps/v1/deployments",
			want: &Route{APIGroup: "apps", APIVersion: "v1", Resource: "deployments"},
		},
		{
			name: "group_namespaced_item",
			path: "/apis/apps/v1/namespaces/demo/deployments/web",
			want: &Route{APIGroup: "apps", APIVersion: "v1", Namespace: "demo", Resource: "deployments", Name: "web"},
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
			want: &Route{APIGroup: "", APIVersion: "v1", Resource: "nodes", Name: "node-1", Subresource: "status"},
		},
		{
			name: "cluster_scoped_scale_subresource",
			path: "/apis/apps/v1/namespaces/demo/deployments/web/scale",
			want: &Route{APIGroup: "apps", APIVersion: "v1", Namespace: "demo", Resource: "deployments", Name: "web", Subresource: "scale"},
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

func TestMergeRFC7396(t *testing.T) {
	tests := []struct {
		name   string
		target string
		patch  string
		want   string
	}{
		{
			name:   "shallow_overwrite",
			target: `{"a":1,"b":2}`,
			patch:  `{"b":99}`,
			want:   `{"a":1,"b":99}`,
		},
		{
			name:   "null_deletes_key",
			target: `{"a":1,"b":2}`,
			patch:  `{"b":null}`,
			want:   `{"a":1}`,
		},
		{
			name:   "nested_merge",
			target: `{"data":{"x":1,"y":2}}`,
			patch:  `{"data":{"y":99,"z":3}}`,
			want:   `{"data":{"x":1,"y":99,"z":3}}`,
		},
		{
			name:   "scalar_patch_replaces_target",
			target: `{"a":1}`,
			patch:  `"replaced"`,
			want:   `"replaced"`,
		},
		{
			name:   "patch_on_non_object_target",
			target: `42`,
			patch:  `{"a":1}`,
			want:   `{"a":1}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, err := mergePatch([]byte(tt.target), []byte(tt.patch))
			if err != nil {
				t.Fatalf("mergePatch: %v", err)
			}

			var got, want any
			_ = json.Unmarshal(out, &got)
			_ = json.Unmarshal([]byte(tt.want), &want)

			if !reflect.DeepEqual(got, want) {
				t.Fatalf("got %s, want %s", out, tt.want)
			}
		})
	}
}

func TestMergePatch_BadJSONReturnsError(t *testing.T) {
	if _, err := mergePatch([]byte(`{bad`), []byte(`{}`)); err == nil {
		t.Fatal("expected error on bad target, got nil")
	}

	if _, err := mergePatch([]byte(`{}`), []byte(`{bad`)); err == nil {
		t.Fatal("expected error on bad patch, got nil")
	}
}

// brokenReader always errors on Read; used to drive applyJSONPatch's
// io.ReadAll failure branch.
type brokenReader struct{}

func (*brokenReader) Read([]byte) (int, error) {
	return 0, errors.New("simulated body read failure")
}

func (*brokenReader) Close() error { return nil }

func TestApplyJSONPatch_BodyReadError(t *testing.T) {
	req := httptest.NewRequest("PATCH", "/", &brokenReader{})
	req.Header.Set("Content-Type", "application/merge-patch+json")
	w := httptest.NewRecorder()

	cur := &corev1.ConfigMap{}
	if _, ok := applyJSONPatch(w, req, cur); ok {
		t.Fatal("expected !ok on broken body")
	}

	if w.Code != 400 {
		t.Fatalf("status: got %d, want 400", w.Code)
	}
}

func TestReadJSON_BodyReadError(t *testing.T) {
	req := httptest.NewRequest("POST", "/", &brokenReader{})
	w := httptest.NewRecorder()

	var dst struct{}
	if readJSON(w, req, &dst) {
		t.Fatal("expected false on broken body")
	}

	if w.Code != 400 {
		t.Fatalf("status: got %d, want 400", w.Code)
	}
}

func TestApplyJSONPatch_BadContentType(t *testing.T) {
	req := httptest.NewRequest("PATCH", "/", io.NopCloser(io.LimitReader(nil, 0)))
	req.Header.Set("Content-Type", "application/xml")
	w := httptest.NewRecorder()

	cur := &corev1.ConfigMap{}
	if _, ok := applyJSONPatch(w, req, cur); ok {
		t.Fatal("expected !ok on bad content-type")
	}

	if w.Code != 400 {
		t.Fatalf("status: got %d, want 400", w.Code)
	}
}

func TestWriteHelpers_StatusShapes(t *testing.T) {
	tests := []struct {
		name string
		fn   func() (int, string)
	}{
		{
			"AlreadyExists",
			func() (int, string) {
				w := httptest.NewRecorder()
				writeAlreadyExists(w, "msg")

				return w.Code, w.Body.String()
			},
		},
		{
			"BadRequest",
			func() (int, string) {
				w := httptest.NewRecorder()
				writeBadRequest(w, "msg")

				return w.Code, w.Body.String()
			},
		},
		{
			"MethodNotAllowed",
			func() (int, string) {
				w := httptest.NewRecorder()
				writeMethodNotAllowed(w, "msg")

				return w.Code, w.Body.String()
			},
		},
	}

	wantCode := map[string]int{"AlreadyExists": 409, "BadRequest": 400, "MethodNotAllowed": 405}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, body := tt.fn()

			if code != wantCode[tt.name] {
				t.Fatalf("status code: got %d, want %d", code, wantCode[tt.name])
			}

			var decoded map[string]any
			if err := json.Unmarshal([]byte(body), &decoded); err != nil {
				t.Fatalf("body not JSON: %v", err)
			}

			if decoded["kind"] != "Status" || decoded["status"] != "Failure" {
				t.Fatalf("body missing Status envelope: %s", body)
			}
		})
	}
}

// TestStartBuildPublishesBuildConfigUpdate: `oc start-build` bumps the
// BuildConfig's status.lastVersion, so a watcher on buildconfigs must see a
// MODIFIED event (it already sees the new Build's ADDED).
func TestStartBuildPublishesBuildConfigUpdate(t *testing.T) {
	api := NewAPIServer()
	uid, cs := api.RegisterClusterWithFlavor(FlavorOpenShift)

	ts := httptest.NewServer(api)
	t.Cleanup(ts.Close)

	base := ts.URL + "/k8s/" + uid + "/apis/build.openshift.io/v1/namespaces/default"

	post := func(path, body string) {
		t.Helper()

		resp, err := http.Post(base+path, "application/json", strings.NewReader(body)) //nolint:noctx // test.
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}

		resp.Body.Close()
	}

	post("/buildconfigs", `{"apiVersion":"build.openshift.io/v1","kind":"BuildConfig","metadata":{"name":"api"},"spec":{}}`)

	sub := cs.reg.getStore(apiGroupOSBuild, "v1", "buildconfigs").watch.subscribe("default")

	defer close(sub.done)

	post("/buildconfigs/api/instantiate", `{}`)

	select {
	case ev := <-sub.ch:
		if ev.Type != EventModified {
			t.Errorf("buildconfig event = %s, want MODIFIED", ev.Type)
		}
	case <-time.After(time.Second):
		t.Error("no MODIFIED event for the BuildConfig after start-build")
	}
}

func TestCompareKubeVersions(t *testing.T) {
	got := []string{"v1beta1", "v1alpha1", "v1", "foo", "v2", "v1beta2", "v2beta1", "v10", "bar"}
	slices.SortFunc(got, compareKubeVersions)

	want := []string{"v10", "v2", "v1", "v2beta1", "v1beta2", "v1beta1", "v1alpha1", "bar", "foo"}
	if !slices.Equal(got, want) {
		t.Fatalf("sorted = %v, want %v", got, want)
	}
}

func TestDiscoveryGroupsListEveryVersion(t *testing.T) {
	defs := []*resourceDef{
		{group: "machine.openshift.io", version: "v1"},
		{group: "machine.openshift.io", version: "v1beta1"},
		{group: "machine.openshift.io", version: "v1beta1"},
		{group: "apps", version: "v1beta2"},
		{group: "", version: "v1"},
	}

	for _, gv := range discoveryGroupsFrom(defs) {
		switch gv.group {
		case "machine.openshift.io":
			if !slices.Equal(gv.versions, []string{"v1", "v1beta1"}) {
				t.Errorf("machine.openshift.io versions = %v, want [v1 v1beta1]", gv.versions)
			}
		case "apps":
			// The typed apps handler serves only v1; a def does not add versions to it.
			if !slices.Equal(gv.versions, []string{"v1"}) {
				t.Errorf("apps versions = %v, want [v1]", gv.versions)
			}
		}
	}
}

func TestGenFromExpression(t *testing.T) {
	cases := []struct {
		from  string
		valid func(string) bool
		want  int
	}{
		{`[\w]{12}`, func(s string) bool { return strings.Trim(s, genAlphabet+genUpper+genNumerals+"_") == "" }, 12},
		{`[\d]{6}`, func(s string) bool { return strings.Trim(s, genNumerals) == "" }, 6},
		{`[\a]{6}`, func(s string) bool { return strings.Trim(s, genAlphabet+genUpper+genNumerals) == "" }, 6},
		{`[\A]{6}`, func(s string) bool { return strings.Trim(s, genSymbols) == "" }, 6},
		{`x-[a-c]{5}`, func(s string) bool { return strings.HasPrefix(s, "x-") && strings.Trim(s[2:], "abc") == "" }, 7},
		{`[α-ω]{8}`, func(s string) bool {
			return strings.Trim(s, "αβγδεζηθικλμνξοπρςστυφχψω") == ""
		}, 8},
	}

	for _, c := range cases {
		got := genFromExpression(c.from)
		if !utf8.ValidString(got) || utf8.RuneCountInString(got) != c.want || !c.valid(got) {
			t.Errorf("genFromExpression(%q) = %q, want %d valid characters", c.from, got, c.want)
		}
	}

	// A class that spans most of Unicode is capped, so it stays fast and small.
	if got := expandCharClass([]rune("\u0000-\U0010FFFF\u0000-\U0010FFFF")); len(got) != maxCharClassSize {
		t.Errorf("wide class expanded to %d runes, want %d", len(got), maxCharClassSize)
	}
}

func TestTemplateAlphaIncludesDigits(t *testing.T) {
	got := string(expandCharClass([]rune{'\\', 'a'}))
	if got != genAlphabet+genUpper+genNumerals {
		t.Fatalf("alphabet = %q", got)
	}
}

func TestTemplateAllRequiredParameters(t *testing.T) {
	tmpl := map[string]any{"parameters": []any{
		map[string]any{"name": "FIRST", "required": true},
		map[string]any{"name": "SECOND", "required": true},
	}}
	_, missing := resolveTemplateParameters(tmpl)
	got, err := json.Marshal(missing)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "[{},{}]" {
		t.Fatalf("missing parameters = %s, want two", got)
	}
}

func TestCRDVersionsShareObjects(t *testing.T) {
	r := newRegistry(nil)
	for _, v := range []string{"v1beta1", "v1beta2"} {
		r.addStore(&resourceDef{group: "example.test", version: v, plural: "widgets", kind: "Widget"})
	}
	first := r.getStore("example.test", "v1beta1", "widgets")
	second := r.getStore("example.test", "v1beta2", "widgets")
	first.items["/one"] = &unstructured.Unstructured{Object: map[string]any{"apiVersion": "example.test/v1beta1", "kind": "Widget"}}
	if second.items["/one"] == nil {
		t.Fatal("served versions have separate objects")
	}
	for _, st := range []*registryStore{first, second} {
		items := st.snapshotLocked("", httptest.NewRequest("GET", "/", nil))
		if len(items) != 1 || items[0].GetAPIVersion() != st.def.apiVersion() {
			t.Fatalf("versioned list = %v", items)
		}
	}
}
