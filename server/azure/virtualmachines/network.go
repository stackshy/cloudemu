package virtualmachines

import "encoding/json"

type networkProfile struct {
	NetworkInterfaces []networkInterfaceRef `json:"networkInterfaces,omitempty"`
	// NetworkAPIVersion and NetworkInterfaceConfigurations are the newer way to
	// declare a VM's NICs inline (templates, VMSS Flex). The configurations are
	// kept opaque and echoed back unchanged.
	NetworkAPIVersion              string            `json:"networkApiVersion,omitempty"`
	NetworkInterfaceConfigurations []json.RawMessage `json:"networkInterfaceConfigurations,omitempty"`
}

type networkInterfaceRef struct {
	ID string `json:"id,omitempty"`
}

// hasNetworkConfig reports whether the profile carries at least one NIC
// reference or NIC configuration (the newer networkApiVersion form).
func hasNetworkConfig(n *networkProfile) bool {
	return n != nil && (len(n.NetworkInterfaces) > 0 || len(n.NetworkInterfaceConfigurations) > 0)
}

// nicIDs returns the ids of the network interfaces n names, for the provider
// to check. It returns none when this server does not serve them.
func (h *Handler) nicIDs(n *networkProfile) []string {
	if n == nil || !h.networkServed {
		return nil
	}

	ids := make([]string, 0, len(n.NetworkInterfaces))

	for _, nic := range n.NetworkInterfaces {
		if nic.ID != "" {
			ids = append(ids, nic.ID)
		}
	}

	return ids
}
