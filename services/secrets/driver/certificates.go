package driver

import "context"

// KVCreateCertificateParams is the Azure Key Vault CreateCertificate payload.
// Subject, DNSNames and ValidityMonths are parsed out of the request policy to
// generate a self-signed X.509 certificate; PolicyRaw is the verbatim policy
// JSON, round-tripped back on GetCertificate so unknown policy fields survive.
type KVCreateCertificateParams struct {
	Subject        string
	DNSNames       []string
	ValidityMonths int
	ContentType    string
	Tags           map[string]string
	Attributes     KVAttributes
	PolicyRaw      []byte
}

// KVCertificate is one Azure Key Vault certificate version. Created, Updated,
// Expires and NotBefore are Unix epoch seconds (0 = unset). CER is the
// DER-encoded X.509 certificate; Thumbprint is its SHA-1 digest (the x5t
// value). PolicyRaw is the verbatim certificate policy JSON.
type KVCertificate struct {
	Name        string
	Version     string
	CER         []byte
	Thumbprint  []byte
	ContentType string
	Tags        map[string]string
	Enabled     bool
	Expires     int64
	NotBefore   int64
	Created     int64
	Updated     int64
	PolicyRaw   []byte
}

// KVDeletedCertificate is a soft-deleted Azure Key Vault certificate with its
// purge schedule. DeletedDate and ScheduledPurgeDate are Unix epoch seconds.
type KVDeletedCertificate struct {
	KVCertificate

	DeletedDate        int64
	ScheduledPurgeDate int64
}

// KeyVaultCertificates is the Azure Key Vault-specific certificate data-plane
// surface: create (self-signed), get, list, versions and soft-delete/recover.
// Like KeyVaultSecrets and KeyVaultKeys it is a type-asserted optional
// interface kept off the shared Secrets interface, so the AWS and GCP providers
// need not model Key Vault certificate semantics.
//
// Every method takes vault, the vault name the request is scoped to (derived by
// the wire layer from the request host). Each vault is an isolated namespace:
// the same certificate name in two different vaults refers to two different
// certificates.
type KeyVaultCertificates interface {
	CreateCertificate(ctx context.Context, vault, name string, params *KVCreateCertificateParams) (*KVCertificate, error)
	GetCertificate(ctx context.Context, vault, name, version string) (*KVCertificate, error)
	ListCertificates(ctx context.Context, vault string) ([]KVCertificate, error)
	ListCertificateVersions(ctx context.Context, vault, name string) ([]KVCertificate, error)
	DeleteCertificate(ctx context.Context, vault, name string) (*KVDeletedCertificate, error)
	GetDeletedCertificate(ctx context.Context, vault, name string) (*KVDeletedCertificate, error)
	ListDeletedCertificates(ctx context.Context, vault string) ([]KVDeletedCertificate, error)
	RecoverDeletedCertificate(ctx context.Context, vault, name string) (*KVCertificate, error)
	PurgeDeletedCertificate(ctx context.Context, vault, name string) error
}

// KVAdminContact is an organization administrator of a certificate issuer.
type KVAdminContact struct {
	FirstName string
	LastName  string
	Email     string
	Phone     string
}

// KVCertificateIssuer is a certificate issuer configuration
// (certificates/issuers/{name}). The credential password is write-only and is
// never returned by a get.
type KVCertificateIssuer struct {
	Name          string
	Provider      string
	AccountID     string
	Password      string
	OrgID         string
	AdminContacts []KVAdminContact
	Enabled       bool
	Created       int64
	Updated       int64
}

// KVCertificateContact is one vault-level certificate contact.
type KVCertificateContact struct {
	Email string
	Name  string
	Phone string
}

// KeyVaultCertificateConfig is the Azure Key Vault certificate issuer and
// contact surface (certificates/issuers/*, certificates/contacts), a
// type-asserted optional interface alongside KeyVaultCertificates. Every method
// is scoped to a vault.
type KeyVaultCertificateConfig interface {
	// SetCertificateIssuer creates or replaces an issuer.
	SetCertificateIssuer(ctx context.Context, vault string, issuer *KVCertificateIssuer) (*KVCertificateIssuer, error)
	GetCertificateIssuer(ctx context.Context, vault, name string) (*KVCertificateIssuer, error)
	// ListCertificateIssuers returns issuers ordered by name.
	ListCertificateIssuers(ctx context.Context, vault string) ([]KVCertificateIssuer, error)
	DeleteCertificateIssuer(ctx context.Context, vault, name string) (*KVCertificateIssuer, error)
	// SetCertificateContacts replaces the vault's contact list.
	SetCertificateContacts(ctx context.Context, vault string, contacts []KVCertificateContact) ([]KVCertificateContact, error)
	// GetCertificateContacts fails with NotFound when no contacts are set.
	GetCertificateContacts(ctx context.Context, vault string) ([]KVCertificateContact, error)
	DeleteCertificateContacts(ctx context.Context, vault string) ([]KVCertificateContact, error)
}
