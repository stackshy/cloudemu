package vnet

import (
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

type dnsRecordSetJSON struct {
	RecordType        string   `json:"recordType"`
	RecordSetName     string   `json:"recordSetName"`
	Fqdn              string   `json:"fqdn"`
	TTL               int64    `json:"ttl"`
	IPAddresses       []string `json:"ipAddresses"`
	ProvisioningState string   `json:"provisioningState"`
}

// recordSetsJSON is the read-only recordSets list of one zone config.
func recordSetsJSON(sets []netdriver.AzurePrivateDNSRecordSet) []dnsRecordSetJSON {
	out := make([]dnsRecordSetJSON, 0, len(sets))

	for i := range sets {
		out = append(out, dnsRecordSetJSON{
			RecordType:        sets[i].RecordType,
			RecordSetName:     sets[i].Name,
			Fqdn:              sets[i].FQDN,
			TTL:               sets[i].TTL,
			IPAddresses:       sets[i].IPAddresses,
			ProvisioningState: provisioningSucceeded,
		})
	}

	return out
}
