package driver

// FirewallRule is a mongo cluster firewall rule: an inclusive IPv4 range
// allowed to reach the cluster.
type FirewallRule struct {
	Name              string `json:"name"`
	StartIPAddress    string `json:"startIpAddress"`
	EndIPAddress      string `json:"endIpAddress"`
	ProvisioningState string `json:"provisioningState"`
}
