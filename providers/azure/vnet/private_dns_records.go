package vnet

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"reflect"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	pddriver "github.com/stackshy/cloudemu/v2/services/privatedns/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// A private endpoint's DNS records: ARM writes an A record with a 10 second
// TTL into each zone of the endpoint's DNS zone groups
// (learn.microsoft.com/azure/private-link/private-endpoint-dns-integration).
const (
	endpointRecordTTL = int64(10)
	// endpointAddressOffset is the endpoint's address within its subnet: Azure
	// reserves the first four addresses, so the first usable one is .4.
	endpointAddressOffset = 4
)

// dnsRecord addresses the A record a private endpoint keeps in one zone.
type dnsRecord struct{ sub, rg, zone, name string }

// same reports whether two records are one.
func (r *dnsRecord) same(o *dnsRecord) bool {
	return strings.EqualFold(r.sub, o.sub) && strings.EqualFold(r.rg, o.rg) &&
		strings.EqualFold(r.zone, o.zone) && strings.EqualFold(r.name, o.name)
}

// zoneOf parses a private DNS zone id.
func zoneOf(zoneID string) (ref driver.AzureResourceID, ok bool) {
	ref, ok = driver.ParseAzureResourceID(zoneID)
	if !ok || ref.Child != "" || !strings.EqualFold(ref.Type, "privateDnsZones") {
		return driver.AzureResourceID{}, false
	}

	return ref, true
}

// endpointRecordName is the record name of pe: the resource it connects to.
func endpointRecordName(pe *driver.AzurePrivateEndpoint) string {
	for _, conns := range [][]driver.AzurePrivateLinkServiceConnection{pe.PrivateLinkServiceConnections, pe.ManualConnections} {
		if len(conns) == 0 {
			continue
		}

		if id := conns[0].PrivateLinkServiceID; id != "" {
			return strings.ToLower(id[strings.LastIndex(id, "/")+1:])
		}

		break
	}

	return pe.Name
}

// endpointIP is the address of pe in its subnet, or "" when it has none.
func (m *Mock) endpointIP(pe *driver.AzurePrivateEndpoint) string {
	sub, _, ok := m.subnetByID(pe.SubnetID)
	if !ok {
		return ""
	}

	_, n, err := net.ParseCIDR(sub.CIDRBlock)
	if err != nil || n.IP.To4() == nil {
		return ""
	}

	out := make(net.IP, net.IPv4len)
	binary.BigEndian.PutUint32(out, binary.BigEndian.Uint32(n.IP.To4())+endpointAddressOffset)

	return out.String()
}

// recordsOf returns the records that zone groups of pe keep under name.
func (m *Mock) recordsOf(pe *driver.AzurePrivateEndpoint, name string, groups []driver.AzurePrivateDNSZoneGroup) []dnsRecord {
	var out []dnsRecord

	for i := range groups {
		for _, c := range groups[i].Configs {
			if ref, ok := zoneOf(c.PrivateDNSZoneID); ok {
				out = append(out, dnsRecord{
					sub: m.means(ref.Subscription, pe.Subscription), rg: ref.ResourceGroup, zone: ref.Name, name: name,
				})
			}
		}
	}

	return out
}

// withRecordSets returns pe's zone groups with the record sets each config
// keeps in its zone.
func (m *Mock) withRecordSets(pe *driver.AzurePrivateEndpoint, groups []driver.AzurePrivateDNSZoneGroup) []driver.AzurePrivateDNSZoneGroup {
	out := cloneDNSZoneGroups(groups)

	ip := m.endpointIP(pe)
	if m.privateDNS == nil || ip == "" {
		return out
	}

	name := endpointRecordName(pe)

	for i := range out {
		for j := range out[i].Configs {
			c := &out[i].Configs[j]

			if ref, ok := zoneOf(c.PrivateDNSZoneID); ok {
				c.RecordSets = []driver.AzurePrivateDNSRecordSet{{
					RecordType: pddriver.RecordTypeA, Name: name, FQDN: name + "." + ref.Name,
					TTL: endpointRecordTTL, IPAddresses: []string{ip},
				}}
			}
		}
	}

	return out
}

// checkDNSZones refuses a group whose configs name a private DNS zone that
// does not exist, the way ARM refuses any missing reference.
func (m *Mock) checkDNSZones(ctx context.Context, pe *driver.AzurePrivateEndpoint, group *driver.AzurePrivateDNSZoneGroup) error {
	if m.privateDNS == nil {
		return nil
	}

	for _, c := range group.Configs {
		ref, ok := zoneOf(c.PrivateDNSZoneID)
		if ok {
			_, err := m.privateDNS.GetPrivateZone(m.refCtx(ctx, &ref), ref.ResourceGroup, ref.Name)
			ok = err == nil
		}

		if !ok {
			return cerrors.NewReasonf(cerrors.InvalidArgument, driver.AzureCodeInvalidResourceReference,
				"Resource %s referenced by resource %s was not found. Please make sure that the referenced resource exists, "+
					"and that both resources are in the same region.", c.PrivateDNSZoneID, m.dnsZoneGroupID(pe, group.Name))
		}
	}

	return nil
}

// dnsZoneGroupID is the ARM id of a zone group of pe. An endpoint lives in the
// subscription of its virtual network.
func (m *Mock) dnsZoneGroupID(pe *driver.AzurePrivateEndpoint, group string) string {
	sub := m.opts.AccountID
	if ref, ok := driver.ParseAzureResourceID(pe.SubnetID); ok {
		sub = ref.Subscription
	}

	return idgen.AzureID(sub, pe.ResourceGroup, "Microsoft.Network", "privateEndpoints", pe.Name) + "/privateDnsZoneGroups/" + group
}

// settleRecords brings each record in line with the stored endpoints. It runs
// after the endpoint change is stored and holds no lock, so it reads the
// wanted address again after each write: when two changes race, whoever wrote
// last sees the final state and corrects the record.
func (m *Mock) settleRecords(ctx context.Context, owner string, records []dnsRecord) error {
	if m.privateDNS == nil {
		return nil
	}

	var errs []error

	for _, r := range records {
		if err := m.settleRecord(ctx, owner, r); err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

func (m *Mock) settleRecord(ctx context.Context, owner string, r dnsRecord) error {
	ip := m.wantedIP(owner, r)

	for {
		if err := m.writeRecord(ctx, r, ip); err != nil {
			return err
		}

		now := m.wantedIP(owner, r)
		if now == ip {
			return nil
		}

		ip = now
	}
}

// wantedIP is the address record r should hold: that of the endpoint owner if
// it still keeps r, else that of another endpoint that does, else "".
func (m *Mock) wantedIP(owner string, r dnsRecord) string {
	keeps := func(pe *driver.AzurePrivateEndpoint) bool {
		for _, have := range m.recordsOf(pe, endpointRecordName(pe), pe.DNSZoneGroups) {
			if have.same(&r) {
				return true
			}
		}

		return false
	}

	if pe, ok := m.azurePrivateEndpoints.Get(owner); ok && keeps(&pe) {
		return m.endpointIP(&pe)
	}

	all := m.azurePrivateEndpoints.SortedValues()
	for i := range all {
		if keeps(&all[i]) {
			return m.endpointIP(&all[i])
		}
	}

	return ""
}

// writeRecord sets record r to ip, or removes it when ip is empty.
func (m *Mock) writeRecord(ctx context.Context, r dnsRecord, ip string) error {
	ctx = scope.WithSubscription(ctx, r.sub)

	if ip == "" {
		if err := m.privateDNS.DeleteRecordSet(ctx, r.rg, r.zone, pddriver.RecordTypeA, r.name); err != nil && !cerrors.IsNotFound(err) {
			return err
		}

		return nil
	}

	ttl := endpointRecordTTL

	_, _, err := m.privateDNS.CreateOrUpdateRecordSet(ctx, r.rg, r.zone, pddriver.RecordTypeA, r.name, pddriver.RecordSet{
		TTL:        &ttl,
		RecordData: map[string]any{"aRecords": []any{map[string]any{"ipv4Address": ip}}},
	})

	return err
}

// changeZoneGroup stores next as the zone group name of an endpoint (nil
// removes it) and settles the records of the old and the new group. When a
// record cannot be written the old group and its records come back. prev is
// nil when the endpoint had no such group.
func (m *Mock) changeZoneGroup(
	ctx context.Context, resourceGroup, endpoint, name string, next *driver.AzurePrivateDNSZoneGroup,
) (prev *driver.AzurePrivateDNSZoneGroup, err error) {
	key := m.endpointKey(ctx, resourceGroup, endpoint)

	pe, prev, ok := m.swapZoneGroup(key, name, next, nil)
	if !ok {
		return nil, privateEndpointNotFound(endpoint)
	}

	var touched []driver.AzurePrivateDNSZoneGroup

	if prev != nil {
		touched = append(touched, *prev)
	}

	// An endpoint without an address writes no record, so it must not clear a
	// record of that name either.
	if next != nil && m.endpointIP(&pe) != "" {
		touched = append(touched, *next)
	}

	records := m.recordsOf(&pe, endpointRecordName(&pe), touched)

	if err = m.settleRecords(ctx, key, records); err != nil {
		m.swapZoneGroup(key, name, prev, next)

		return prev, errors.Join(err, m.settleRecords(ctx, key, records))
	}

	return prev, nil
}

// moveEndpointRecords settles the records of an endpoint whose connection or
// subnet changed. The endpoint write reports no error, so a record that cannot
// be written is left as it is.
func (m *Mock) moveEndpointRecords(ctx context.Context, key string, prev, next *driver.AzurePrivateEndpoint) {
	oldName, name := endpointRecordName(prev), endpointRecordName(next)

	ip := m.endpointIP(next)
	if oldName == name && m.endpointIP(prev) == ip {
		return
	}

	records := m.recordsOf(prev, oldName, prev.DNSZoneGroups)
	if ip != "" && !strings.EqualFold(oldName, name) {
		records = append(records, m.recordsOf(next, name, next.DNSZoneGroups)...)
	}

	_ = m.settleRecords(ctx, key, records)
}

// swapZoneGroup replaces the zone group name of the endpoint at key with next
// (nil removes it) and returns the endpoint and the group it had. With only
// set, a group that is no longer equal to it is left alone.
func (m *Mock) swapZoneGroup(key, name string, next, only *driver.AzurePrivateDNSZoneGroup) (
	pe driver.AzurePrivateEndpoint, prev *driver.AzurePrivateDNSZoneGroup, ok bool,
) {
	m.peMu.Lock()
	defer m.peMu.Unlock()

	pe, ok = m.azurePrivateEndpoints.Get(key)
	if !ok {
		return pe, nil, false
	}

	groups := make([]driver.AzurePrivateDNSZoneGroup, 0, len(pe.DNSZoneGroups)+1)
	put := next != nil

	for i := range pe.DNSZoneGroups {
		g := pe.DNSZoneGroups[i]
		if !strings.EqualFold(g.Name, name) {
			groups = append(groups, g)
			continue
		}

		prev = &g

		if put {
			groups = append(groups, *next)
			put = false
		}
	}

	if put {
		groups = append(groups, *next)
	}

	if only != nil && !reflect.DeepEqual(prev, only) {
		return pe, prev, true
	}

	pe.DNSZoneGroups = cloneDNSZoneGroups(groups)
	m.azurePrivateEndpoints.Set(key, pe)

	return pe, prev, true
}
