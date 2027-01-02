package driver

import "github.com/stackshy/cloudemu/v2/services/scope"

// OCIVCNDomainSuffix is the DNS suffix shared by VCNs and their subnets.
const OCIVCNDomainSuffix = "oraclevcn.com"

// OCINetworkDetails are the attributes OCI shows on a resource that its portable
// type has no field for, and the tags every update carries. The server uses them
// as parts of an answer or an update.
type OCINetworkDetails interface {
	Scope(id string) scope.Scope
	Created(id string) string
	Defaults(vcnID string) OCIDefaultResources
	VCNCIDRs(vcnID string) []string
	SubnetDomainName(subnetID string) string
	SetTags(id string, tags map[string]string) error
	SetVCNDefinedTags(id string, tags map[string]map[string]string) error
}
