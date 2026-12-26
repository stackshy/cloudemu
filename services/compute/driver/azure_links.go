package driver

// The Azure compute rules that cross services: what a virtual machine reads
// from its network interfaces and a disk encryption set from its key vault. The
// Azure provider owns them; this file holds the shapes they share.

// AzureCodeNetworkInterfaceNotFound is the ARM code, carried as the error
// reason, that refuses a virtual machine whose network profile names a network
// interface that does not exist.
const AzureCodeNetworkInterfaceNotFound = "NetworkInterfaceNotFound"
