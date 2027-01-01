package firewall_test

import (
	"context"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

// A policy GET lists its rule collection groups, the firewalls using it and
// its child policies; rule collections only hold rules of their type.
func TestSDKPolicyReferencesAndRuleTypes(t *testing.T) {
	ts := newServer(t)
	ctx := context.Background()
	pols := policyClient(t, ts)
	groups, err := armnetwork.NewFirewallPolicyRuleCollectionGroupsClient(testSub, sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatal(err)
	}

	putPolicy := func(name string, base *armnetwork.SubResource) {
		p, perr := pols.BeginCreateOrUpdate(ctx, testRG, name, armnetwork.FirewallPolicy{
			Location: to.Ptr("eastus"), Properties: &armnetwork.FirewallPolicyPropertiesFormat{BasePolicy: base},
		}, nil)
		if perr != nil {
			t.Fatal(perr)
		}

		if _, perr = p.PollUntilDone(ctx, nil); perr != nil {
			t.Fatal(perr)
		}
	}

	putPolicy(polName, nil)
	putPolicy("child", &armnetwork.SubResource{ID: to.Ptr(policyID(polName))})
	createFirewall(t, firewallClient(t, ts), sampleFirewall(policyID(polName)))

	putGroup := func(name string, coll armnetwork.FirewallPolicyRuleCollectionClassification) error {
		p, gerr := groups.BeginCreateOrUpdate(ctx, testRG, polName, name, armnetwork.FirewallPolicyRuleCollectionGroup{
			Properties: &armnetwork.FirewallPolicyRuleCollectionGroupProperties{
				Priority:        to.Ptr[int32](200),
				RuleCollections: []armnetwork.FirewallPolicyRuleCollectionClassification{coll},
			},
		}, nil)
		if gerr != nil {
			return gerr
		}

		_, gerr = p.PollUntilDone(ctx, nil)

		return gerr
	}

	filter := &armnetwork.FirewallPolicyFilterRuleCollection{
		Name: to.Ptr("net"), Priority: to.Ptr[int32](300),
		RuleCollectionType: to.Ptr(armnetwork.FirewallPolicyRuleCollectionTypeFirewallPolicyFilterRuleCollection),
		Action:             &armnetwork.FirewallPolicyFilterRuleCollectionAction{Type: to.Ptr(armnetwork.FirewallPolicyFilterRuleCollectionActionTypeAllow)},
		Rules: []armnetwork.FirewallPolicyRuleClassification{&armnetwork.Rule{
			Name: to.Ptr("r"), RuleType: to.Ptr(armnetwork.FirewallPolicyRuleTypeNetworkRule),
			IPProtocols:          []*armnetwork.FirewallPolicyRuleNetworkProtocol{to.Ptr(armnetwork.FirewallPolicyRuleNetworkProtocolTCP)},
			SourceAddresses:      []*string{to.Ptr("*")},
			DestinationAddresses: []*string{to.Ptr("*")},
			DestinationPorts:     []*string{to.Ptr("443")},
		}},
	}
	if err := putGroup("g1", filter); err != nil {
		t.Fatal(err)
	}

	badNAT := &armnetwork.FirewallPolicyNatRuleCollection{
		Name: to.Ptr("nat"), Priority: to.Ptr[int32](300),
		RuleCollectionType: to.Ptr(armnetwork.FirewallPolicyRuleCollectionTypeFirewallPolicyNatRuleCollection),
		Action:             &armnetwork.FirewallPolicyNatRuleCollectionAction{Type: to.Ptr(armnetwork.FirewallPolicyNatRuleCollectionActionTypeDNAT)},
		Rules: []armnetwork.FirewallPolicyRuleClassification{&armnetwork.Rule{
			Name: to.Ptr("r"), RuleType: to.Ptr(armnetwork.FirewallPolicyRuleTypeNetworkRule),
		}},
	}
	if err := putGroup("g2", badNAT); err == nil {
		t.Fatal("NAT collection holding a NetworkRule accepted")
	}

	got, err := pols.Get(ctx, testRG, polName, nil)
	if err != nil {
		t.Fatal(err)
	}

	p := got.Properties
	if len(p.RuleCollectionGroups) != 1 || *p.RuleCollectionGroups[0].ID != policyID(polName)+"/ruleCollectionGroups/g1" {
		t.Errorf("ruleCollectionGroups = %v", p.RuleCollectionGroups)
	}

	if len(p.Firewalls) != 1 || *p.Firewalls[0].ID != fwID() {
		t.Errorf("firewalls = %v", p.Firewalls)
	}

	if len(p.ChildPolicies) != 1 || *p.ChildPolicies[0].ID != policyID("child") {
		t.Errorf("childPolicies = %v", p.ChildPolicies)
	}
}
