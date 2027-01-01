// archguard:path features/topology/fixture.go
package topology

import netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"

func fromLayers(l netdriver.RuleLayer) int { return len(l.Rules) }

func fromGroup(g *netdriver.SecurityGroupInfo) int {
	return len(g.IngressRules) // want
}

func azureOnly(r netdriver.AzureNSGRule) string { // want
	return r.Name
}
