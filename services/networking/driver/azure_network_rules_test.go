package driver

import (
	"errors"
	"testing"
)

func TestValidateAzureNSGRules(t *testing.T) {
	r := func(name, dir string, prio int) AzureNSGRule {
		return AzureNSGRule{Name: name, Direction: dir, Priority: prio}
	}

	cases := []struct {
		name  string
		rules []AzureNSGRule
		code  string // "" ok, "-" a plain InvalidArgument
	}{
		{"ok", []AzureNSGRule{r("a", "Inbound", 100), r("b", "Outbound", 100), r("c", "Inbound", 4096)}, ""},
		{"same priority and direction", []AzureNSGRule{r("a", "Inbound", 100), r("b", "inbound", 100)}, AzureCodeSecurityRuleConflict},
		{"too low", []AzureNSGRule{r("a", "Inbound", 99)}, AzureCodeSecurityRuleInvalidPriority},
		{"too high", []AzureNSGRule{r("a", "Inbound", 4097)}, AzureCodeSecurityRuleInvalidPriority},
		{"reserved name", []AzureNSGRule{r("AllowVnetInBound", "Inbound", 100)}, "-"},
	}

	for _, tc := range cases {
		err := ValidateAzureNSGRules(tc.rules)

		var re *AzureRuleError

		switch {
		case tc.code == "" && err != nil, tc.code != "" && err == nil:
			t.Errorf("%s: err = %v", tc.name, err)
		case tc.code == "-" && errors.As(err, &re):
			t.Errorf("%s: want a plain error, got %v", tc.name, re.Code)
		case tc.code != "" && tc.code != "-" && (!errors.As(err, &re) || re.Code != tc.code):
			t.Errorf("%s: err = %v, want code %s", tc.name, err, tc.code)
		}
	}
}

func TestOverlappingAzurePrefixes(t *testing.T) {
	got := OverlappingAzurePrefixes([]string{"10.0.0.0/16", "192.168.0.0/24", "bad"}, []string{"10.0.5.0/24", "172.16.0.0/12", "x"})
	if len(got) != 1 || got[0] != "10.0.0.0/16" {
		t.Fatalf("overlap = %v", got)
	}

	if err := (&AzureRuleError{Code: "C", Message: "m"}); err.Error() != "m" || err.Unwrap() == nil {
		t.Fatal("AzureRuleError accessors")
	}
}
