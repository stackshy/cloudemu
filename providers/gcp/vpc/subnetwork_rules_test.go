package vpc

import (
	"context"
	"encoding/json"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const (
	badPurpose = "Invalid value for field 'resource.purpose': 'WEB'. Must be PRIVATE, PRIVATE_RFC_1918, PRIVATE_NAT, " +
		"PRIVATE_SERVICE_CONNECT, PEER_MIGRATION, REGIONAL_MANAGED_PROXY, GLOBAL_MANAGED_PROXY or INTERNAL_HTTPS_LOAD_BALANCER."
	badStack       = "Invalid value for field 'resource.stackType': 'IPV5'. Must be IPV4_ONLY, IPV4_IPV6 or IPV6_ONLY."
	badRole        = "Invalid value for field 'resource.role': 'SPARE'. Must be ACTIVE or BACKUP."
	badRolePrivate = "Invalid value for field 'resource.role': 'BACKUP'. Role is only valid for proxy-only subnetworks."
)

func TestGCPSubnetworkInsertRules(t *testing.T) {
	for name, tc := range map[string]struct {
		spec driver.GCPSubnetworkSpec
		want string
	}{
		"valid": {spec: driver.GCPSubnetworkSpec{
			Name: "s1", IPCIDRRange: "10.0.0.0/29", Purpose: "REGIONAL_MANAGED_PROXY", StackType: "IPV4_IPV6", Role: "BACKUP",
		}},
		"no range": {spec: driver.GCPSubnetworkSpec{Name: "s1"}},
		"name":     {want: "name required"},
		"range": {
			spec: driver.GCPSubnetworkSpec{Name: "s1", IPCIDRRange: "10.0.0.1/24"},
			want: "Invalid value for field 'resource.ipCidrRange': '10.0.0.1/24'. Invalid CIDR range.",
		},
		"mask": {
			spec: driver.GCPSubnetworkSpec{Name: "s1", IPCIDRRange: "10.0.0.0/30", Purpose: "WEB"},
			want: "Invalid value for field 'resource.ipCidrRange': '10.0.0.0/30'. Must be an IPv4 range with a mask from /4 to /29.",
		},
		"purpose first":   {spec: driver.GCPSubnetworkSpec{Name: "s1", Purpose: "WEB", StackType: "IPV5"}, want: badPurpose},
		"stack first":     {spec: driver.GCPSubnetworkSpec{Name: "s1", StackType: "IPV5", Role: "SPARE"}, want: badStack},
		"role":            {spec: driver.GCPSubnetworkSpec{Name: "s1", Role: "SPARE"}, want: badRole},
		"role on private": {spec: driver.GCPSubnetworkSpec{Name: "s1", Role: "BACKUP"}, want: badRolePrivate},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := newTestMock().CheckGCPSubnetworkInsert(context.Background(), &tc.spec)
			wantRefusal(t, err, tc.want)
		})
	}
}

func TestGCPSubnetworkPatchRules(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	cur := &driver.GCPSubnetworkState{Fingerprint: "ab+/", Purpose: "GLOBAL_MANAGED_PROXY"}

	for fingerprint, want := range map[string]string{
		"":     "Invalid value for field 'resource.fingerprint': ''. Fingerprint is required.",
		"else": "Precondition Failed",
	} {
		// The fingerprint is checked before any field.
		_, err := m.CheckGCPSubnetworkPatch(ctx, cur, &driver.GCPSubnetworkSpec{Fingerprint: fingerprint, Purpose: "WEB"})
		if !cerrors.IsFailedPrecondition(err) || cerrors.Message(err) != want {
			t.Errorf("fingerprint %q: err = %v, want FailedPrecondition %q", fingerprint, err, want)
		}
	}

	_, err := m.CheckGCPSubnetworkPatch(ctx, cur, &driver.GCPSubnetworkSpec{Fingerprint: "ab-_", Role: "BACKUP"})
	wantRefusal(t, err, "")

	_, err = m.CheckGCPSubnetworkPatch(ctx, &driver.GCPSubnetworkState{Fingerprint: "a"},
		&driver.GCPSubnetworkSpec{Fingerprint: "a", Role: "BACKUP"})
	wantRefusal(t, err, badRolePrivate)
}

func TestGCPSubnetworkFlowLogRules(t *testing.T) {
	const (
		on       = `{"enable":true,"aggregationInterval":"INTERVAL_5_SEC","flowSampling":0.5,"metadata":"EXCLUDE_ALL_METADATA"}`
		custom   = `{"enable":true,"metadata":"CUSTOM_METADATA","metadataFields":["src_vpc"]}`
		field    = "Invalid value for field 'resource.logConfig."
		interval = "Must be INTERVAL_5_SEC, INTERVAL_30_SEC, INTERVAL_1_MIN, INTERVAL_5_MIN, INTERVAL_10_MIN or INTERVAL_15_MIN."
	)

	yes := true

	for name, tc := range map[string]struct {
		enable                     *bool
		logConfig, stored, purpose string
		wantStored, wantErr        string
	}{
		"none":            {stored: on},
		"defaults":        {enable: &yes, wantStored: on},
		"off, no default": {logConfig: `{"enable":false}`, wantStored: `{"enable":false}`},
		"cleared":         {logConfig: `null`, stored: on},
		"merged": {
			logConfig: `{"flowSampling":1}`, stored: on,
			wantStored: `{"enable":true,"aggregationInterval":"INTERVAL_5_SEC","flowSampling":1,"metadata":"EXCLUDE_ALL_METADATA"}`,
		},
		"stored list dropped": {
			logConfig: `{"metadata":"EXCLUDE_ALL_METADATA"}`, stored: custom, wantStored: on,
		},
		"proxy":    {enable: &yes, purpose: "REGIONAL_MANAGED_PROXY", wantErr: field + "enable': 'true'. VPC flow logs are not supported on a subnetwork with purpose REGIONAL_MANAGED_PROXY."},
		"interval": {logConfig: `{"aggregationInterval":"HOURLY"}`, wantErr: field + "aggregationInterval': 'HOURLY'. " + interval},
		"sampling": {logConfig: `{"flowSampling":1.5}`, wantErr: field + "flowSampling': '1.5'. Must be between 0 and 1."},
		"metadata": {logConfig: `{"metadata":"SOME"}`, wantErr: field + "metadata': 'SOME'. Must be EXCLUDE_ALL_METADATA, INCLUDE_ALL_METADATA or CUSTOM_METADATA."},
		"list without custom": {
			logConfig: `{"metadataFields":["a","b"]}`,
			wantErr:   field + "metadataFields': 'a,b'. Can only be specified when metadata is CUSTOM_METADATA.",
		},
		"malformed": {
			logConfig: `{"enable":"yes"}`,
			wantErr:   "json: cannot unmarshal string into Go struct field subnetLogConfig.enable of type bool",
		},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := newTestMock().CheckGCPSubnetworkPatch(context.Background(),
				&driver.GCPSubnetworkState{Fingerprint: "a", Purpose: tc.purpose, LogConfig: tc.stored},
				&driver.GCPSubnetworkSpec{Fingerprint: "a", EnableFlowLogs: tc.enable, LogConfig: json.RawMessage(tc.logConfig)})

			wantRefusal(t, err, tc.wantErr)

			if got != tc.wantStored {
				t.Errorf("stored = %s, want %s", got, tc.wantStored)
			}
		})
	}
}

func TestGCPSubnetworkRangeRules(t *testing.T) {
	r := func(name, cidr string) driver.GCPSecondaryRange {
		return driver.GCPSecondaryRange{RangeName: name, IPCIDRRange: cidr}
	}

	for name, tc := range map[string]struct {
		secondary []driver.GCPSecondaryRange
		want      string
	}{
		"valid":  {secondary: []driver.GCPSecondaryRange{r("a", "10.1.0.0/24"), r("b", "fd00::/64")}},
		"syntax": {secondary: []driver.GCPSecondaryRange{r("a", "10.1.0.1/24")}, want: "Invalid secondary IpCidrRange: 10.1.0.1/24."},
		"mask": {
			secondary: []driver.GCPSecondaryRange{r("a", "10.1.0.0/24"), r("b", "fd00::/48")},
			want: "Invalid value for field 'resource.secondaryIpRanges[1].ipCidrRange': 'fd00::/48'. " +
				"Must be an IPv4 range with a mask from /4 to /29 or an IPv6 range with a /64 mask.",
		},
		"no name":        {secondary: []driver.GCPSecondaryRange{r("", "10.1.0.0/24")}, want: "Invalid secondary range name: ''."},
		"duplicate name": {secondary: []driver.GCPSecondaryRange{r("a", "10.1.0.0/24"), r("a", "10.2.0.0/24")}, want: "Invalid secondary range name: 'a'."},
		"overlap": {
			secondary: []driver.GCPSecondaryRange{r("a", "10.0.0.0/28")},
			want:      "Invalid IPCidrRange: 10.0.0.0/28 conflicts with 10.0.0.0/24 of the same subnetwork.",
		},
		"every range before any overlap": {
			secondary: []driver.GCPSecondaryRange{r("a", "10.0.0.0/28"), r("b", "bad")},
			want:      "Invalid secondary IpCidrRange: bad.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			wantRefusal(t, newTestMock().CheckGCPSubnetworkRanges(context.Background(), "10.0.0.0/24", tc.secondary), tc.want)
		})
	}
}

func TestGCPSubnetworkExpansionRules(t *testing.T) {
	for expanded, want := range map[string]string{
		"10.0.0.0/20": "",
		"10.0.0.0/24": `range "10.0.0.0/24" must be a superset of the current range "10.0.0.0/24"`,
		"10.1.0.0/16": `range "10.1.0.0/16" must be a superset of the current range "10.0.0.0/24"`,
		"wide":        `range "wide" is not a valid CIDR`,
		"10.0.1.0/20": "Invalid value for field 'ipCidrRange': '10.0.1.0/20'. Invalid CIDR range.",
		"0.0.0.0/3":   "Invalid value for field 'ipCidrRange': '0.0.0.0/3'. Must be an IPv4 range with a mask from /4 to /29.",
	} {
		wantRefusal(t, newTestMock().CheckGCPSubnetworkExpansion(context.Background(), "10.0.0.0/24", expanded), want)
	}
}
