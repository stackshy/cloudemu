package vpc

import (
	"context"
	"encoding/json"
	"maps"
	"slices"

	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// autoModeRanges is GCP's published auto mode IPv4 plan: one /20 per region
// carved from 10.128.0.0/9 (cloud.google.com/vpc/docs/subnets#ip-ranges).
var autoModeRanges = map[string]string{ //nolint:gochecknoglobals // static lookup table
	"us-central1":             "10.128.0.0/20",
	"europe-west1":            "10.132.0.0/20",
	"us-west1":                "10.138.0.0/20",
	"asia-east1":              "10.140.0.0/20",
	"us-east1":                "10.142.0.0/20",
	"asia-northeast1":         "10.146.0.0/20",
	"asia-southeast1":         "10.148.0.0/20",
	"us-east4":                "10.150.0.0/20",
	"australia-southeast1":    "10.152.0.0/20",
	"europe-west2":            "10.154.0.0/20",
	"europe-west3":            "10.156.0.0/20",
	"southamerica-east1":      "10.158.0.0/20",
	"asia-south1":             "10.160.0.0/20",
	"northamerica-northeast1": "10.162.0.0/20",
	"europe-west4":            "10.164.0.0/20",
	"europe-north1":           "10.166.0.0/20",
	"us-west2":                "10.168.0.0/20",
	"asia-east2":              "10.170.0.0/20",
	"europe-west6":            "10.172.0.0/20",
	"asia-northeast2":         "10.174.0.0/20",
	"asia-northeast3":         "10.178.0.0/20",
	"us-west3":                "10.180.0.0/20",
	"us-west4":                "10.182.0.0/20",
	"asia-southeast2":         "10.184.0.0/20",
	"europe-central2":         "10.186.0.0/20",
	"northamerica-northeast2": "10.188.0.0/20",
	"asia-south2":             "10.190.0.0/20",
	"australia-southeast2":    "10.192.0.0/20",
	"southamerica-west1":      "10.194.0.0/20",
	"europe-west8":            "10.198.0.0/20",
	"europe-west9":            "10.200.0.0/20",
	"us-east5":                "10.202.0.0/20",
	"europe-southwest1":       "10.204.0.0/20",
	"us-south1":               "10.206.0.0/20",
	"me-west1":                "10.208.0.0/20",
	"europe-west12":           "10.210.0.0/20",
	"me-central1":             "10.212.0.0/20",
	"europe-west10":           "10.214.0.0/20",
	"me-central2":             "10.216.0.0/20",
	"africa-south1":           "10.218.0.0/20",
	"northamerica-south1":     "10.224.0.0/20",
	"europe-north2":           "10.226.0.0/20",
	"asia-southeast3":         "10.232.0.0/20",
}

// createAutoSubnets creates the per-region subnetworks of the auto mode network
// v, each named after the network. A failure takes the network with it.
func (m *Mock) createAutoSubnets(ctx context.Context, v *vpcData) error {
	name := v.Tags[NetworkNameTag]

	for _, region := range slices.Sorted(maps.Keys(autoModeRanges)) {
		if _, err := m.CreateSubnet(ctx, driver.SubnetConfig{
			VPCID:            v.ID,
			CIDRBlock:        autoModeRanges[region],
			AvailabilityZone: region,
			Tags: map[string]string{
				driver.GCPSubnetNameTag:    name,
				driver.GCPSubnetNetworkTag: name,
				driver.GCPAutoSubnetTag:    tagTrue,
			},
		}); err != nil {
			_ = m.DeleteVPC(ctx, v.ID)

			return err
		}
	}

	return nil
}

// autoModeCIDR is the range all auto mode subnetworks lie in.
const autoModeCIDR = "10.128.0.0/9"

// defaultRulePriority is the priority of the rules of a default network.
const defaultRulePriority = 65534

const (
	firewallNameTag = "cloudemu:gcpFwName"
	firewallSpecTag = "cloudemu:gcpFwSpec"
	tagTrue         = "true"
)

type networkRule struct {
	name, description, source string
	allowed                   []map[string]any
}

// defaultNetworkRules are the firewall rules of a new default network
// (cloud.google.com/firewall/docs/firewalls#more_rules_default_vpc).
func defaultNetworkRules() []networkRule {
	allow := func(protocol string, ports ...string) map[string]any {
		rule := map[string]any{"IPProtocol": protocol}
		if len(ports) > 0 {
			rule["ports"] = ports
		}

		return rule
	}

	const (
		allPorts = "0-65535"
		anywhere = "0.0.0.0/0"
	)

	return []networkRule{
		{
			"default-allow-internal", "Allow internal traffic on the default network", autoModeCIDR,
			[]map[string]any{allow("tcp", allPorts), allow("udp", allPorts), allow("icmp")},
		},
		{"default-allow-ssh", "Allow SSH from anywhere", anywhere, []map[string]any{allow("tcp", "22")}},
		{"default-allow-rdp", "Allow RDP from anywhere", anywhere, []map[string]any{allow("tcp", "3389")}},
		{"default-allow-icmp", "Allow ICMP from anywhere", anywhere, []map[string]any{allow("icmp")}},
	}
}

// CreateDefaultNetwork gives a new project the auto mode network "default" and
// its firewall rules. A project gets it once: a deleted one stays deleted.
//
//cloudemu:nointercept a side effect of the project create, not a Compute call
func (m *Mock) CreateDefaultNetwork(ctx context.Context, project string) {
	if project == "" || !m.defaulted.SetIfAbsent(project, true) {
		return
	}

	ctx = scope.WithProject(ctx, project)

	// Both creates only fail on input that is fixed here.
	v, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: autoModeCIDR, Tags: map[string]string{
		NetworkNameTag:                  driver.GCPDefaultNetwork,
		driver.GCPAutoModeTag:           tagTrue,
		driver.GCPNetworkDescriptionTag: "Default network for the project",
	}})
	if err != nil {
		return
	}

	m.createDefaultRules(ctx, v.ID)
}

func (m *Mock) createDefaultRules(ctx context.Context, vpcID string) {
	for _, r := range defaultNetworkRules() {
		spec, _ := json.Marshal(map[string]any{
			"network": "global/networks/" + driver.GCPDefaultNetwork, "priority": defaultRulePriority,
			"direction": "INGRESS", "allowed": r.allowed, "sourceRanges": []string{r.source},
		})

		_, _ = m.CreateSecurityGroup(ctx, driver.SecurityGroupConfig{
			Name: r.name, Description: r.description, VPCID: vpcID,
			Tags: map[string]string{firewallNameTag: r.name, firewallSpecTag: string(spec)},
		})
	}
}

// dropDefaultNetwork removes the default network of project with its
// subnetworks and firewall rules, for a restore that brings its own.
func (m *Mock) dropDefaultNetwork(project string) {
	v, ok := m.findNetwork(project, driver.GCPDefaultNetwork)
	if !ok {
		return
	}

	_, _ = m.subnets.DeleteWhere(func(_ string, s *subnetData) (bool, error) { return s.VPCID == v.ID, nil })
	_, _ = m.securityGroups.DeleteWhere(func(_ string, g *sgData) (bool, error) { return g.VPCID == v.ID, nil })
	m.vpcs.Delete(v.ID)
}
