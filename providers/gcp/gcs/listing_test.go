package gcs

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// TestCompileGlob covers the syntax table of
// https://cloud.google.com/storage/docs/json_api/v1/objects/list.
func TestCompileGlob(t *testing.T) {
	for _, tc := range []struct {
		pattern   string
		match, no []string
	}{
		{"foo*bar", []string{"foobar", "foo-bar"}, []string{"foo/bar", "xfoobar", "foobarx"}},
		{"foo?bar", []string{"foo-bar", "fooébar"}, []string{"foobar", "foo/bar"}},
		{"foo**bar", []string{"foobar", "foo/a/bar"}, []string{"foo/ba"}},
		{"foo/**/bar", []string{"foo/bar", "foo/baz/bar", "foo/a/b/bar"}, []string{"foobar", "foo/xbar"}},
		{"**/bar", []string{"bar", "a/bar"}, []string{"xbar"}},
		{"foo**/bar", []string{"foo/bar", "fooa/b/bar"}, []string{"foobar"}},
		{"**/", []string{"a/", "a/b/"}, []string{"a", "a/b"}},
		{"**?", []string{"a", "a/b"}, []string{"a/"}},
		{"foo/bar/*?", []string{"foo/bar/dog.jpeg"}, []string{"foo/bar/", "foo/bar/a/b"}},
		{"[abc].txt", []string{"a.txt"}, []string{"d.txt", "ab.txt", "axtxt"}},
		{"[0-9XYZa-z]", []string{"5", "Y", "q"}, []string{"A", "-"}},
		{"[!0-9XYZa-z]", []string{"A"}, []string{"5", "Y", "q"}},
		{"[^abc]", []string{"d", "^"}, []string{"a"}},
		{`[a\-c]`, []string{"a", "-", "c"}, []string{"b"}},
		{`[\]\\]`, []string{"]", `\`}, []string{"["}},
		{"[a-]", []string{"a", "-"}, []string{"b"}},
		{"{foo,{a,b}{x,y},bar}", []string{"foo", "ax", "by", "bar"}, []string{"a", "foobar"}},
		{"{foo*,*bar}", []string{"foox", "xbar"}, []string{"xfoo", "foo/x"}},
		{`\?\*\[\{a,b\}`, []string{"?*[{a,b}"}, []string{"xx[{a,b}"}},
		{"a.b+(c)|d$", []string{"a.b+(c)|d$"}, []string{"axb+(c)|d$"}},
		{"a*", []string{"a\nb"}, nil},
	} {
		re, err := compileGlob(tc.pattern)
		require.NoError(t, err, tc.pattern)

		for _, name := range tc.match {
			assert.True(t, re.MatchString(name), "%s must match %q", tc.pattern, name)
		}

		for _, name := range tc.no {
			assert.False(t, re.MatchString(name), "%s must not match %q", tc.pattern, name)
		}
	}

	for _, pattern := range []string{"{a/b,c}", `{a\/b}`, "{a**}", "{a", "[a", "[!", "[z-a]", `a\`} {
		_, err := compileGlob(pattern)
		assert.True(t, cerrors.IsInvalidArgument(err), "%s: got %v", pattern, err)
	}
}
