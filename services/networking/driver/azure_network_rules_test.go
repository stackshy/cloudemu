package driver

import (
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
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
		{"same priority and direction", []AzureNSGRule{r("a", "Inbound", 100), r("b", "inbound", 100)}, AzureReasonSecurityRuleConflict},
		{"too low", []AzureNSGRule{r("a", "Inbound", 99)}, AzureReasonSecurityRuleInvalidPriority},
		{"too high", []AzureNSGRule{r("a", "Inbound", 4097)}, AzureReasonSecurityRuleInvalidPriority},
		{"reserved name", []AzureNSGRule{r("AllowVnetInBound", "Inbound", 100)}, "-"},
	}

	for _, tc := range cases {
		err := ValidateAzureNSGRules(tc.rules)

		reason := cerrors.ReasonOf(err)

		switch {
		case tc.code == "" && err != nil, tc.code != "" && err == nil:
			t.Errorf("%s: err = %v", tc.name, err)
		case tc.code == "-" && reason != "":
			t.Errorf("%s: want a plain error, got %v", tc.name, reason)
		case tc.code != "" && tc.code != "-" && (!cerrors.IsInvalidArgument(err) || reason != tc.code):
			t.Errorf("%s: err = %v, want code %s", tc.name, err, tc.code)
		}
	}
}

func TestOverlappingAzurePrefixes(t *testing.T) {
	got := OverlappingAzurePrefixes([]string{"10.0.0.0/16", "192.168.0.0/24", "bad"}, []string{"10.0.5.0/24", "172.16.0.0/12", "x"})
	if len(got) != 1 || got[0] != "10.0.0.0/16" {
		t.Fatalf("overlap = %v", got)
	}
}

func TestValidateAzureNSGRuleValues(t *testing.T) {
	base := AzureNSGRule{
		Name: "r1", Priority: 100, Direction: "Inbound", Access: "Allow", Protocol: "Tcp",
		SourcePortRange: "*", DestinationPortRange: "22",
	}

	cases := []struct {
		name string
		set  func(*AzureNSGRule)
		ok   bool
	}{
		{"lower case", func(r *AzureNSGRule) { r.Protocol, r.Direction, r.Access = "udp", "outbound", "deny" }, true},
		{"any protocol", func(r *AzureNSGRule) { r.Protocol = "*" }, true},
		{"esp", func(r *AzureNSGRule) { r.Protocol = "Esp" }, true},
		{"port bounds", func(r *AzureNSGRule) { r.DestinationPortRange = "0-65535" }, true},
		{"unknown protocol", func(r *AzureNSGRule) { r.Protocol = "Foo" }, false},
		{"unknown direction", func(r *AzureNSGRule) { r.Direction = "Sideways" }, false},
		{"unknown access", func(r *AzureNSGRule) { r.Access = "Maybe" }, false},
		{"port too high", func(r *AzureNSGRule) { r.DestinationPortRange = "70000" }, false},
		{"reversed range", func(r *AzureNSGRule) { r.SourcePortRange = "90-80" }, false},
		{"bad entry in list", func(r *AzureNSGRule) {
			r.DestinationPortRange, r.DestinationPortRanges = "", []string{"80", "http"}
		}, false},
	}

	for _, c := range cases {
		rule := base
		c.set(&rule)

		err := ValidateAzureNSGRule(&rule, nil)
		if c.ok && err != nil {
			t.Errorf("%s: %v", c.name, err)
		}

		if !c.ok && !cerrors.IsInvalidArgument(err) {
			t.Errorf("%s: want InvalidArgument, got %v", c.name, err)
		}
	}
}
