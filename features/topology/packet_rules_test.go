package topology

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// fakeNetworking gives each instance the layers a test wants.
type fakeNetworking struct {
	netdriver.Networking
	layers map[string][]netdriver.RuleLayer
}

func (*fakeNetworking) Attach(_ context.Context, a *netdriver.Attachment) error {
	a.VPCID = "net"

	return nil
}

func (f *fakeNetworking) PacketRules(_ context.Context, a *netdriver.Attachment) ([]netdriver.RuleLayer, error) {
	return f.layers[a.InstanceID], nil
}

type fakeCompute struct {
	computedriver.Compute
	instances map[string]computedriver.Instance
}

func (f *fakeCompute) DescribeInstances(
	_ context.Context, ids []string, _ []computedriver.DescribeFilter, _ ...computedriver.DescribeInstancesOptions,
) ([]computedriver.Instance, error) {
	return []computedriver.Instance{f.instances[ids[0]]}, nil
}

func rule(egress bool, action netdriver.PacketAction, port int, peer netdriver.Peer) netdriver.PacketRule {
	return netdriver.PacketRule{
		SourceID: "r", Priority: 100, Egress: egress, Action: action, Protocol: "tcp", FromPort: port, ToPort: port,
		Peers: []netdriver.Peer{peer},
	}
}

// TestCanConnectFollowsLayers runs the evaluator over made-up layers of the
// destination: 10.0.1.5 (src, tag "app") asks for TCP 443 on 10.0.2.5 (dst).
func TestCanConnectFollowsLayers(t *testing.T) {
	const (
		in  = false
		out = true
	)

	anyone := netdriver.Peer{CIDR: anyAddress}
	allow := rule(in, netdriver.PacketAllow, 443, anyone)
	deny := rule(in, netdriver.PacketDeny, 443, anyone)
	next := rule(in, netdriver.PacketNext, 443, anyone)

	plain := func(rules ...netdriver.PacketRule) netdriver.RuleLayer {
		return netdriver.RuleLayer{Name: "group", Stateful: true, Rules: rules}
	}
	final := func(rules ...netdriver.PacketRule) netdriver.RuleLayer {
		return netdriver.RuleLayer{Name: "firewall", Stateful: true, Final: true, Rules: rules}
	}
	stateless := func(rules ...netdriver.PacketRule) netdriver.RuleLayer {
		return netdriver.RuleLayer{Name: "network ACL", SubnetBoundary: true, Rules: rules}
	}

	tests := map[string]struct {
		dst    []netdriver.RuleLayer
		subnet string // of dst; src is in "a"
		want   bool
		reason string
	}{
		"no layers":                    {want: true},
		"no rule matches":              {dst: []netdriver.RuleLayer{plain()}, reason: "no ingress rule allows tcp:443 from 10.0.1.5"},
		"first match wins":             {dst: []netdriver.RuleLayer{plain(deny, allow)}, reason: "denies"},
		"every plain layer must allow": {dst: []netdriver.RuleLayer{plain(allow), plain(deny)}, reason: "group r denies"},
		"final allow ends it":          {dst: []netdriver.RuleLayer{final(allow), final(deny)}, want: true},
		"final deny ends it":           {dst: []netdriver.RuleLayer{final(deny), final(allow)}, reason: "firewall r denies"},
		"final without a match":        {dst: []netdriver.RuleLayer{final(), final(deny)}, reason: "denies"},
		"next goes to the next layer":  {dst: []netdriver.RuleLayer{final(next, allow), final(deny)}, reason: "denies"},
		"other port": {
			dst: []netdriver.RuleLayer{plain(rule(in, netdriver.PacketAllow, 22, anyone))}, reason: "no ingress rule",
		},
		"tag peer": {
			dst: []netdriver.RuleLayer{plain(rule(in, netdriver.PacketAllow, 443, netdriver.Peer{NetworkTag: "app"}))}, want: true,
		},
		"other tag": {
			dst:    []netdriver.RuleLayer{plain(rule(in, netdriver.PacketAllow, 443, netdriver.Peer{NetworkTag: "db"}))},
			reason: "no ingress rule",
		},
		"service account peer": {
			dst: []netdriver.RuleLayer{plain(rule(in, netdriver.PacketAllow, 443, netdriver.Peer{ServiceAccount: "app@x"}))}, want: true,
		},
		"peer in the network": {
			dst:  []netdriver.RuleLayer{plain(rule(in, netdriver.PacketAllow, 443, netdriver.Peer{CIDR: anyAddress, VPCIDs: []string{"net"}}))},
			want: true,
		},
		"peer in another network": {
			dst:    []netdriver.RuleLayer{plain(rule(in, netdriver.PacketAllow, 443, netdriver.Peer{CIDR: anyAddress, VPCIDs: []string{"x"}}))},
			reason: "no ingress rule",
		},
		"peer outside": {
			dst:    []netdriver.RuleLayer{plain(rule(in, netdriver.PacketAllow, 443, netdriver.Peer{Outside: "Internet"}))},
			reason: "no ingress rule",
		},
		"stateless without the answer": {
			dst: []netdriver.RuleLayer{stateless(allow)}, subnet: "b", reason: "no egress rule allows tcp:50000 to 10.0.1.5",
		},
		"stateless with the answer": {
			dst:    []netdriver.RuleLayer{stateless(allow, rule(out, netdriver.PacketAllow, ephemeralPort, anyone))},
			subnet: "b", want: true,
		},
		"inside one subnet": {dst: []netdriver.RuleLayer{stateless(deny)}, subnet: "a", want: true},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			compute := &fakeCompute{instances: map[string]computedriver.Instance{
				"src": {
					ID: "src", State: "running", PrivateIP: "10.0.1.5", SubnetID: "a",
					NetworkTags: []string{"app"}, ServiceAccounts: []string{"app@x"},
				},
				"dst": {ID: "dst", State: "running", PrivateIP: "10.0.2.5", SubnetID: tt.subnet},
			}}
			engine := New(compute, &fakeNetworking{layers: map[string][]netdriver.RuleLayer{"dst": tt.dst}}, nil)

			got, err := engine.CanConnect(t.Context(), ConnectivityQuery{SrcInstanceID: "src", DstInstanceID: "dst", Port: 443, Protocol: "tcp"})
			require.NoError(t, err)
			assert.Equal(t, tt.want, got.Allowed, got.Reason)
			assert.Contains(t, got.Reason, tt.reason)
		})
	}
}
