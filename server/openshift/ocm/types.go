package ocm

import ocmdriver "github.com/stackshy/cloudemu/v2/services/ocm/driver"

// OCM wire shapes for /api/clusters_mgmt/v1. OCM models every resource with a
// "kind" discriminator and link sub-objects ({kind:"...Link", id:"..."}); the
// rosa CLI and OCM SDK decode these shapes.

type ocmLink struct {
	Kind string `json:"kind,omitempty"`
	ID   string `json:"id,omitempty"`
	Href string `json:"href,omitempty"`
}

type ocmURL struct {
	URL string `json:"url,omitempty"`
}

type ocmCluster struct {
	Kind             string  `json:"kind"`
	ID               string  `json:"id"`
	Href             string  `json:"href"`
	Name             string  `json:"name"`
	State            string  `json:"state"`
	CloudProvider    ocmLink `json:"cloud_provider"`
	Region           ocmLink `json:"region"`
	OpenShiftVersion string  `json:"openshift_version"`
	Version          ocmLink `json:"version"`
	API              ocmURL  `json:"api"`
	Console          ocmURL  `json:"console"`
	Product          ocmLink `json:"product"`

	Properties map[string]string `json:"properties,omitempty"`
	AWS        *ocmAWS           `json:"aws,omitempty"`
}

// ocmAWS is the aws block of an OCM cluster; only the STS role ARNs rosa
// filters and reports on are modeled.
type ocmAWS struct {
	STS *ocmSTS `json:"sts,omitempty"`
}

type ocmSTS struct {
	RoleARN        string `json:"role_arn,omitempty"`
	SupportRoleARN string `json:"support_role_arn,omitempty"`
}

type ocmClusterList struct {
	Kind  string       `json:"kind"`
	Page  int          `json:"page"`
	Size  int          `json:"size"`
	Total int          `json:"total"`
	Items []ocmCluster `json:"items"`
}

// ocmCredentials is the clusters/{id}/credentials response — OCM returns the
// kubeconfig as a raw YAML string.
type ocmCredentials struct {
	Kind       string `json:"kind"`
	Kubeconfig string `json:"kubeconfig"`
}

// ocmError is the OCM error envelope.
type ocmError struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Href   string `json:"href"`
	Code   string `json:"code"`
	Reason string `json:"reason"`
}

// ocmErrorsPath is the collection real OCM links an error's href under.
const ocmErrorsPath = "/api/clusters_mgmt/v1/errors/"

// tokenResponse is the SSO token endpoint response.
type tokenResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int    `json:"expires_in"`
	Scope       string `json:"scope"`
}

const clustersHref = "/api/clusters_mgmt/v1/clusters/"

// toOCMCluster converts a stored cluster to its OCM JSON shape.
func toOCMCluster(c *ocmdriver.Cluster) ocmCluster {
	return ocmCluster{
		Kind:             "Cluster",
		ID:               c.ID,
		Href:             clustersHref + c.ID,
		Name:             c.Name,
		State:            c.State,
		CloudProvider:    ocmLink{Kind: "CloudProviderLink", ID: c.CloudProvider},
		Region:           ocmLink{Kind: "CloudRegionLink", ID: c.Region},
		OpenShiftVersion: c.Version,
		Version:          ocmLink{Kind: "VersionLink", ID: "openshift-v" + c.Version},
		API:              ocmURL{URL: c.APIURL},
		Console:          ocmURL{URL: c.ConsoleURL},
		Product:          ocmLink{Kind: "ProductLink", ID: c.Product},
		Properties:       c.Properties,
		AWS:              toOCMAWS(c),
	}
}

// toOCMAWS returns the aws block for a cluster created with STS roles, or nil.
func toOCMAWS(c *ocmdriver.Cluster) *ocmAWS {
	if c.STSRoleARN == "" && c.STSSupportRoleARN == "" {
		return nil
	}

	return &ocmAWS{STS: &ocmSTS{RoleARN: c.STSRoleARN, SupportRoleARN: c.STSSupportRoleARN}}
}

type ocmRegion struct {
	Kind          string  `json:"kind"`
	ID            string  `json:"id"`
	Href          string  `json:"href"`
	DisplayName   string  `json:"display_name"`
	Enabled       bool    `json:"enabled"`
	CloudProvider ocmLink `json:"cloud_provider"`
}

type ocmRegionList struct {
	Kind  string      `json:"kind"`
	Page  int         `json:"page"`
	Size  int         `json:"size"`
	Total int         `json:"total"`
	Items []ocmRegion `json:"items"`
}

type ocmClusterStatus struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Href  string `json:"href"`
	State string `json:"state"`
}
