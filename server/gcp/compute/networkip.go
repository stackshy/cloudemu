package compute

// firstNetworkIP returns the first explicit networkIP the caller set on a NIC:
// an IP, or a reference to a reserved address, which gcloud sends for
// --private-network-ip NAME. The compute provider leases it, or the first free
// IP when it is empty.
func firstNetworkIP(nics []networkInterface) string {
	for i := range nics {
		if nics[i].NetworkIP != "" {
			return nics[i].NetworkIP
		}
	}

	return ""
}
