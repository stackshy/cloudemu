package route53resolver

import "github.com/stackshy/cloudemu/v2/services/route53resolver/driver"

// Rule type variants the ListFirewallRuleTypes RuleType filter accepts.
const (
	ruleTypeContentCategory = "FirewallAdvancedContentCategory"
	ruleTypeThreatCategory  = "FirewallAdvancedThreatCategory"
	ruleTypeDNSThreat       = "DnsThreatProtection"
	ruleTypePartnerThreat   = "PartnerThreatProtection"
)

func validRuleTypeVariant(v string) bool {
	switch v {
	case ruleTypeContentCategory, ruleTypeThreatCategory, ruleTypeDNSThreat, ruleTypePartnerThreat:
		return true
	default:
		return false
	}
}

//nolint:gochecknoglobals // fixed filter-name table.
var ruleTypeFilters = map[string]filterField[driver.FirewallRuleType]{
	"ruletype": func(t *driver.FirewallRuleType) []string { return one(t.RuleType) },
}

// firewallRuleTypeCatalog is the set of RuleType/Value pairs the AWS API
// reference and SDK documentation name for ListFirewallRuleTypes. AWS publishes
// no exhaustive list, so only documented pairs are returned:
// FirewallAdvancedContentCategory/VIOLENCE_AND_HATE_SPEECH and
// FirewallAdvancedThreatCategory/PHISHING appear as examples, and the other two
// variants are listed without a value. Subscription details for
// PartnerThreatProtection depend on a Marketplace product the emulator has no
// record of, so none are returned.
func firewallRuleTypeCatalog() []driver.FirewallRuleType {
	return []driver.FirewallRuleType{
		{
			RuleType: ruleTypeContentCategory, Value: "VIOLENCE_AND_HATE_SPEECH",
			DisplayName: "Violence and hate speech", Description: "Domains categorized as violence and hate speech",
		},
		{
			RuleType: ruleTypeThreatCategory, Value: "PHISHING",
			DisplayName: "Phishing", Description: "Domains categorized as phishing",
		},
		{
			RuleType: ruleTypeDNSThreat, DisplayName: "DNS threat protection",
			Description: "AWS-managed DNS threat protection",
		},
		{
			RuleType: ruleTypePartnerThreat, DisplayName: "Partner threat protection",
			Description: "Partner-managed threat feed",
		},
	}
}
