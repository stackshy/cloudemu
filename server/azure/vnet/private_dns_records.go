package vnet

import (
	"context"
	"encoding/binary"
	"net"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	pddriver "github.com/stackshy/cloudemu/v2/services/privatedns/driver"
)

// A private endpoint's DNS records: ARM writes an A record with a 10 second
// TTL into each zone of the endpoint's DNS zone groups.
const (
	peRecordType = "A"
	peRecordTTL  = int64(10)
	// peAddressOffset is the endpoint's address within its subnet: Azure
	// reserves the first four addresses, so the first usable one is .4.
	peAddressOffset = 4
)

// peRecord is the A record a private endpoint writes into a zone.
type peRecord struct {
	name string
	ip   string
}

type dnsRecordSetJSON struct {
	RecordType        string   `json:"recordType"`
	RecordSetName     string   `json:"recordSetName"`
	Fqdn              string   `json:"fqdn"`
	TTL               int64    `json:"ttl"`
	IPAddresses       []string `json:"ipAddresses"`
	ProvisioningState string   `json:"provisioningState"`
}

// SetPrivateDNS wires the private DNS store a DNS zone group validates its
// zones against and writes the endpoint's A records into.
func (h *Handler) SetPrivateDNS(p pddriver.PrivateDNS) {
	h.pdns = p
}

// privateEndpointRecord is the A record of the endpoint rg/name: named after
// the resource it connects to, pointing at the endpoint's subnet address.
func (h *Handler) privateEndpointRecord(ctx context.Context, rg, name string) (peRecord, bool) {
	svc, ok := h.net.(netdriver.AzurePrivateLink)
	if !ok {
		return peRecord{}, false
	}

	pe, ok := svc.GetAzurePrivateEndpoint(ctx, rg, name)
	if !ok {
		return peRecord{}, false
	}

	rec := peRecord{name: pe.Name}

	conns := append(append([]netdriver.AzurePrivateLinkServiceConnection{}, pe.PrivateLinkServiceConnections...), pe.ManualConnections...)
	if len(conns) > 0 && conns[0].PrivateLinkServiceID != "" {
		id := conns[0].PrivateLinkServiceID
		rec.name = strings.ToLower(id[strings.LastIndex(id, "/")+1:])
	}

	if sub, _ := h.subnetByARMID(ctx, pe.SubnetID); sub != nil {
		rec.ip = addressInCIDR(sub.CIDRBlock, peAddressOffset)
	}

	return rec, true
}

// addressInCIDR is the IPv4 address offset places into cidr, or "".
func addressInCIDR(cidr string, offset uint32) string {
	_, n, err := net.ParseCIDR(cidr)
	if err != nil || n.IP.To4() == nil {
		return ""
	}

	out := make(net.IP, net.IPv4len)
	binary.BigEndian.PutUint32(out, binary.BigEndian.Uint32(n.IP.To4())+offset)

	return out.String()
}

// zoneOf splits a private DNS zone id into its resource group and name.
func zoneOf(zoneID string) (rg, name string, ok bool) {
	zp, ok := azurearm.ParsePath(zoneID)
	if !ok || !strings.EqualFold(zp.ResourceType, "privateDnsZones") || zp.ResourceName == "" {
		return "", "", false
	}

	return zp.ResourceGroup, zp.ResourceName, true
}

// checkDNSZones refuses a group whose configs name a private DNS zone that
// does not exist, the way ARM refuses any missing reference.
func (h *Handler) checkDNSZones(ctx context.Context, w http.ResponseWriter, groupID string, g *netdriver.AzurePrivateDNSZoneGroup) bool {
	if h.pdns == nil {
		return true
	}

	for _, c := range g.Configs {
		rg, name, ok := zoneOf(c.PrivateDNSZoneID)
		if ok {
			_, err := h.pdns.GetPrivateZone(ctx, rg, name)
			ok = err == nil
		}

		if !ok {
			azurearm.WriteError(w, http.StatusBadRequest, "InvalidResourceReference", "Resource "+c.PrivateDNSZoneID+
				" referenced by resource "+groupID+" was not found. Please make sure that the referenced resource exists, "+
				"and that both resources are in the same region.")

			return false
		}
	}

	return true
}

// syncDNSRecords writes rec into every zone of next and removes it from the
// zones of prev that next no longer names.
func (h *Handler) syncDNSRecords(ctx context.Context, rec peRecord, prev, next []netdriver.AzurePrivateDNSZoneConfig) {
	if h.pdns == nil || rec.ip == "" {
		return
	}

	keep := map[string]bool{}

	for _, c := range next {
		rg, zone, ok := zoneOf(c.PrivateDNSZoneID)
		if !ok {
			continue
		}

		keep[strings.ToLower(c.PrivateDNSZoneID)] = true
		ttl := peRecordTTL

		_, _, _ = h.pdns.CreateOrUpdateRecordSet(ctx, rg, zone, peRecordType, rec.name, pddriver.RecordSet{
			TTL:        &ttl,
			RecordData: map[string]any{"aRecords": []any{map[string]any{"ipv4Address": rec.ip}}},
		})
	}

	for _, c := range prev {
		if keep[strings.ToLower(c.PrivateDNSZoneID)] {
			continue
		}

		if rg, zone, ok := zoneOf(c.PrivateDNSZoneID); ok {
			_ = h.pdns.DeleteRecordSet(ctx, rg, zone, peRecordType, rec.name)
		}
	}
}

// removeEndpointRecords deletes the A records every DNS zone group of the
// endpoint rg/name wrote, before the endpoint goes away.
func (h *Handler) removeEndpointRecords(ctx context.Context, rg, name string) {
	svc, ok := h.net.(netdriver.AzurePrivateDNSZoneGroups)
	if !ok || h.pdns == nil {
		return
	}

	rec, ok := h.privateEndpointRecord(ctx, rg, name)
	if !ok {
		return
	}

	groups, err := svc.ListAzurePrivateDNSZoneGroups(ctx, rg, name)
	if err != nil {
		return
	}

	for i := range groups {
		h.syncDNSRecords(ctx, rec, groups[i].Configs, nil)
	}
}

// recordSetsJSON is the read-only recordSets list of one zone config.
func recordSetsJSON(rec peRecord, zoneID string, wired bool) []dnsRecordSetJSON {
	_, zone, ok := zoneOf(zoneID)
	if !wired || !ok || rec.ip == "" {
		return []dnsRecordSetJSON{}
	}

	return []dnsRecordSetJSON{{
		RecordType:        peRecordType,
		RecordSetName:     rec.name,
		Fqdn:              rec.name + "." + zone,
		TTL:               peRecordTTL,
		IPAddresses:       []string{rec.ip},
		ProvisioningState: provisioningSucceeded,
	}}
}
