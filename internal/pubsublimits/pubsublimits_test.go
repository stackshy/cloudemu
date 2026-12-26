package pubsublimits

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestCheckID(t *testing.T) {
	for id, want := range map[string]bool{
		"abc": true, "Orders-1_a.b~c+d%e": true, strings.Repeat("a", 255): true,
		"ab": false, strings.Repeat("a", 256): false, "1abc": false, "a b c": false, "Google-topic": false,
	} {
		assert.Equal(t, want, CheckID("topic", id) == nil, id)
	}
}

func TestCheckRetention(t *testing.T) {
	for in, want := range map[string]bool{
		"": true, "600s": true, "2678400s": true, "600.5s": true,
		"599s": false, "2678401s": false, "10m": false, "-1s": false, "s": false, "1e300s": false,
	} {
		assert.Equal(t, want, CheckRetention(in) == nil, in)
	}

	d, ok := ParseDuration("1.5s")
	assert.True(t, ok)
	assert.Equal(t, 1500*time.Millisecond, d)
}

func TestCheckLabels(t *testing.T) {
	many := map[string]string{}
	for i := range maxLabels + 1 {
		many[fmt.Sprintf("k%d", i)] = "v"
	}

	for _, tt := range []struct {
		name   string
		labels map[string]string
		want   bool
	}{
		{"none", nil, true},
		{"letters, digits, - and _", map[string]string{"a-1_b": "x-1_y", "é": ""}, true},
		{"empty key", map[string]string{"": "v"}, false},
		{"digit first", map[string]string{"1a": "v"}, false},
		{"upper case key", map[string]string{"aB": "v"}, false},
		{"upper case value", map[string]string{"a": "V"}, false},
		{"long value", map[string]string{"a": strings.Repeat("v", maxLabelRune+1)}, false},
		{"too many", many, false},
	} {
		assert.Equal(t, tt.want, CheckLabels(tt.labels) == nil, tt.name)
	}
}
