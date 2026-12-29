package ec2filter

import (
	"strings"
	"testing"
)

func TestMatch(t *testing.T) {
	for _, tc := range []struct {
		pattern, field string
		want           bool
	}{
		{"terraform-*", "terraform-2024", true},
		{"terraform-*", "terraform-", true},
		{"terraform-*", "my-terraform-1", false},
		{"*form*", "terraform-1", true},
		{"a*b*c", "axxbyyc", true},
		{"a*b*c", "axxbyy", false},
		{"t?.micro", "t3.micro", true},
		{"t?.micro", "t.micro", true},
		{"t?.micro", "t3a.micro", false},
		{"web", "web", true},
		{"web", "Web", false},
		{`\*amazon\?\\`, `*amazon?\`, true},
		{`\*amazon\?\\`, `xamazon?\`, false},
		{`end\`, `end\`, true},
		{"*", "", false},
		{"", "", true},
		{"h?llo-*", "höllo-ü", true},
	} {
		if got := Match([]string{"other", tc.pattern}, tc.field); got != tc.want {
			t.Errorf("Match(%q, %q) = %v, want %v", tc.pattern, tc.field, got, tc.want)
		}
	}
}

func TestMatchTagAcceptsAnEmptyValue(t *testing.T) {
	if !MatchTag([]string{"*"}, "") || MatchTag([]string{"a*"}, "") {
		t.Error("only * matches an empty tag value")
	}
}

func TestManyWildcardsStayCheap(t *testing.T) {
	if Match([]string{strings.Repeat("*a", 60)}, strings.Repeat("a", 5000)+"b") {
		t.Error("the field ends in b")
	}
}
