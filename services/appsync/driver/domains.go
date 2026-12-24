package driver

import "context"

// Association statuses of a custom-domain API association.
const (
	AssociationProcessing = "PROCESSING"
	AssociationSuccess    = "SUCCESS"
)

// DomainName is an AppSync custom domain name (DomainNameConfig on the wire).
type DomainName struct {
	DomainName        string
	DomainNameArn     string
	CertificateArn    string
	Description       string
	AppsyncDomainName string
	HostedZoneID      string
	Tags              map[string]string
}

// DomainNameInput is the input to CreateDomainName and UpdateDomainName.
// UpdateDomainName only changes Description.
type DomainNameInput struct {
	DomainName     string
	CertificateArn string
	Description    string
	Tags           map[string]string
}

// APIAssociation maps an API to a custom domain.
type APIAssociation struct {
	DomainName        string
	APIID             string
	AssociationStatus string
	DeploymentDetail  string
}

// Domains is the custom-domain-name surface of AppSync.
type Domains interface {
	CreateDomainName(ctx context.Context, in *DomainNameInput) (*DomainName, error)
	GetDomainName(ctx context.Context, name string) (*DomainName, error)
	UpdateDomainName(ctx context.Context, in *DomainNameInput) (*DomainName, error)
	DeleteDomainName(ctx context.Context, name string) error
	ListDomainNames(ctx context.Context, page Page) (domains []DomainName, nextToken string, err error)

	AssociateAPI(ctx context.Context, domainName, apiID string) (*APIAssociation, error)
	GetAPIAssociation(ctx context.Context, domainName string) (*APIAssociation, error)
	DisassociateAPI(ctx context.Context, domainName string) error
}
