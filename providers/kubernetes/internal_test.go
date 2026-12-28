// Internal tests for unexported helpers: JSON-merge-patch semantics and resource-version bumping that don't get hit by the external
// HTTP tests.

package kubernetes

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	k8sdriver "github.com/stackshy/cloudemu/v2/services/kubernetescluster/driver"
)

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

func TestPatchTyped_BadContentType(t *testing.T) {
	req := &Request{Verb: VerbPatch, PatchType: "application/xml", Body: []byte(`{}`)}

	_, err := patchTyped(req, &corev1.ConfigMap{})
	if cerrors.ReasonOf(err) != string(metav1.StatusReasonBadRequest) {
		t.Fatalf("bad content-type: got %v, want a BadRequest", err)
	}
}

// TestStartBuildPublishesBuildConfigUpdate: `oc start-build` bumps the
// BuildConfig's status.lastVersion, so a watcher on buildconfigs must see a
// MODIFIED event (it already sees the new Build's ADDED).
func TestStartBuildPublishesBuildConfigUpdate(t *testing.T) {
	api := NewAPIServer()
	uid, cs := api.RegisterClusterWithFlavor(k8sdriver.FlavorOpenShift)

	if _, err := api.Do(context.Background(), uid, Request{
		Verb: VerbCreate, Group: apiGroupOSBuild, Version: "v1", Resource: "buildconfigs", Namespace: "default",
		Body: []byte(`{"apiVersion":"build.openshift.io/v1","kind":"BuildConfig","metadata":{"name":"api"},"spec":{}}`),
	}); err != nil {
		t.Fatalf("create buildconfig: %v", err)
	}

	sub := cs.reg.getStore(apiGroupOSBuild, "v1", "buildconfigs").watch.subscribe("default")

	defer close(sub.done)

	if _, err := api.Do(context.Background(), uid, Request{
		Verb: VerbCreate, Group: apiGroupOSBuild, Version: "v1", Resource: "buildconfigs", Namespace: "default",
		Name: "api", Subresource: "instantiate", Body: []byte(`{}`),
	}); err != nil {
		t.Fatalf("instantiate: %v", err)
	}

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
		items := st.snapshotLocked("")
		if len(items) != 1 || items[0].GetAPIVersion() != st.def.apiVersion() {
			t.Fatalf("versioned list = %v", items)
		}
	}
}
