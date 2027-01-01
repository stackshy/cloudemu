package appsync

import (
	"context"
	"regexp"
	"sort"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	acmdriver "github.com/stackshy/cloudemu/v2/services/acm/driver"
	"github.com/stackshy/cloudemu/v2/services/appsync/driver"
)

const (
	// cloudFrontHostedZoneID is the fixed Route 53 hosted zone every
	// CloudFront-fronted AppSync custom domain aliases to (the CloudFront
	// alias-target zone in the Route 53 docs).
	cloudFrontHostedZoneID = "Z2FDTNDATAQYW2"

	// domainCertRegion is the only region AppSync accepts an ACM certificate
	// from: custom domains sit behind CloudFront.
	domainCertRegion = "us-east-1"

	maxDomainNameLen  = 253
	maxDescriptionLen = 255
	domainARNMarker   = ":domainnames/"
)

var (
	// Patterns from the AppSync CreateDomainName API reference.
	domainNameRe = regexp.MustCompile(`^(\*[a-z\d-]*\.)?([a-z\d-]+\.)+[a-z\d]+$`)
	domainCertRe = regexp.MustCompile(`^arn:[a-z-]+:(acm|iam):[a-z0-9-]*:\d{12}:(certificate|server-certificate)/[A-Za-z0-9._/+=,@-]+$`)
)

// CertificateResolver is the slice of ACM a custom domain needs to verify its
// certificate. Without it any well-formed certificate ARN is accepted.
type CertificateResolver interface {
	DescribeCertificate(ctx context.Context, arn string) (*acmdriver.Certificate, error)
}

// SetCertificateResolver wires ACM so domain certificates are checked against
// real certificates.
func (m *Mock) SetCertificateResolver(r CertificateResolver) {
	m.certs = r
}

// domainData is one custom domain plus its (at most one) API association.
type domainData struct {
	cfg   driver.DomainName
	assoc *driver.APIAssociation
}

func (m *Mock) domainARN(name string) string {
	return idgen.AWSARN("appsync", m.opts.Region, m.opts.AccountID, "domainnames/"+name)
}

func (m *Mock) getDomain(name string) (*domainData, error) {
	dd, ok := m.domains.Get(name)
	if !ok {
		return nil, notFound("The domain name %s was not found", name)
	}

	return dd, nil
}

func copyDomain(d *driver.DomainName) driver.DomainName {
	out := *d
	out.Tags = copyTags(d.Tags)

	return out
}

// checkDomainInput validates the fields shared by create and update.
func checkDomainInput(in *driver.DomainNameInput) error {
	if len(in.Description) > maxDescriptionLen {
		return badRequest("Description must have length less than or equal to %d", maxDescriptionLen)
	}

	return nil
}

// checkCertificate validates certificateArn: well-formed, an ACM certificate
// must be in us-east-1 and, when ACM is wired, exist and be issued.
func (m *Mock) checkCertificate(ctx context.Context, arn string) error {
	if !domainCertRe.MatchString(arn) {
		return badRequest("Value '%s' at 'certificateArn' failed to satisfy constraint: Member must be a valid certificate ARN", arn)
	}

	parts := strings.SplitN(arn, ":", 6) //nolint:mnd // ARN has 6 colon-separated fields
	if parts[2] != "acm" {
		return nil
	}

	if parts[3] != domainCertRegion {
		return badRequest("The ACM certificate must be in the %s Region", domainCertRegion)
	}

	if m.certs == nil {
		return nil
	}

	cert, err := m.certs.DescribeCertificate(ctx, arn)
	if err != nil {
		return badRequest("The certificate %s was not found", arn)
	}

	if cert.Status != acmdriver.StatusIssued {
		return badRequest("The certificate %s is not issued (status %s)", arn, cert.Status)
	}

	return nil
}

// CreateDomainName creates a custom domain name.
func (m *Mock) CreateDomainName(ctx context.Context, in *driver.DomainNameInput) (*driver.DomainName, error) {
	if in.DomainName == "" || len(in.DomainName) > maxDomainNameLen || !domainNameRe.MatchString(in.DomainName) {
		return nil, badRequest("Value '%s' at 'domainName' failed to satisfy constraint: Member must satisfy regular expression pattern: %s",
			in.DomainName, domainNameRe.String())
	}

	if err := checkDomainInput(in); err != nil {
		return nil, err
	}

	if err := m.checkCertificate(ctx, in.CertificateArn); err != nil {
		return nil, err
	}

	label, err := idgen.AppSyncDomainLabel()
	if err != nil {
		return nil, err
	}

	dd := &domainData{cfg: driver.DomainName{
		DomainName:        in.DomainName,
		DomainNameArn:     m.domainARN(in.DomainName),
		CertificateArn:    in.CertificateArn,
		Description:       in.Description,
		AppsyncDomainName: "d" + label + ".cloudfront.net",
		HostedZoneID:      cloudFrontHostedZoneID,
		Tags:              copyTags(in.Tags),
	}}

	if !m.domains.SetIfAbsent(in.DomainName, dd) {
		return nil, badRequest("The domain name %s already exists", in.DomainName)
	}

	out := copyDomain(&dd.cfg)

	return &out, nil
}

// GetDomainName returns a custom domain name.
func (m *Mock) GetDomainName(_ context.Context, name string) (*driver.DomainName, error) {
	dd, err := m.getDomain(name)
	if err != nil {
		return nil, err
	}

	out := copyDomain(&dd.cfg)

	return &out, nil
}

// UpdateDomainName changes a domain's description; the certificate and
// computed fields are not updatable.
func (m *Mock) UpdateDomainName(_ context.Context, in *driver.DomainNameInput) (*driver.DomainName, error) {
	if err := checkDomainInput(in); err != nil {
		return nil, err
	}

	dd, err := m.getDomain(in.DomainName)
	if err != nil {
		return nil, err
	}

	var result *driver.DomainName

	err = m.editDomain(dd, func(dd *domainData) error {
		dd.cfg.Description = in.Description
		out := copyDomain(&dd.cfg)

		result = &out

		return nil
	})

	return result, err
}

// DeleteDomainName removes a domain that has no associated API.
func (m *Mock) DeleteDomainName(_ context.Context, name string) error {
	inUse := false

	found := m.domains.UpdateOrDelete(name, func(dd *domainData) (*domainData, bool) {
		inUse = m.liveAssociation(dd) != nil

		return dd, inUse
	})
	if !found {
		return notFound("The domain name %s was not found", name)
	}

	if inUse {
		return badRequest("The domain name %s has an associated API; disassociate it before deleting", name)
	}

	m.assocSettle.Clear(name)

	return nil
}

// ListDomainNames returns a page of domains ordered by name.
func (m *Mock) ListDomainNames(_ context.Context, page driver.Page) ([]driver.DomainName, string, error) {
	if err := validatePage(page); err != nil {
		return nil, "", err
	}

	all := make([]driver.DomainName, 0, m.domains.Len())

	for _, dd := range m.domains.All() {
		all = append(all, copyDomain(&dd.cfg))
	}

	sort.Slice(all, func(i, j int) bool { return all[i].DomainName < all[j].DomainName })

	start, end, next := paginate(len(all), page)

	return all[start:end], next, nil
}

// liveAssociation returns the domain's association, or nil when none exists or
// its API was deleted.
func (m *Mock) liveAssociation(dd *domainData) *driver.APIAssociation {
	if dd.assoc == nil {
		return nil
	}

	if _, ok := m.apis.Get(dd.assoc.APIID); !ok {
		dd.assoc = nil

		m.assocSettle.Clear(dd.cfg.DomainName)

		return nil
	}

	out := *dd.assoc
	out.AssociationStatus = m.assocSettle.State(dd.cfg.DomainName, m.now(), dd.assoc.AssociationStatus)

	return &out
}

// AssociateAPI maps an API to a domain, replacing any existing association.
func (m *Mock) AssociateAPI(_ context.Context, domainName, apiID string) (*driver.APIAssociation, error) {
	dd, err := m.getDomain(domainName)
	if err != nil {
		return nil, err
	}

	ad, err := m.getAPI(apiID)
	if err != nil {
		return nil, err
	}

	visibility := ad.api.Visibility

	if visibility == driver.VisibilityPrivate {
		return nil, badRequest("Private APIs can not be associated with custom domains")
	}

	var out *driver.APIAssociation

	err = m.editDomain(dd, func(dd *domainData) error {
		dd.assoc = &driver.APIAssociation{DomainName: domainName, APIID: apiID, AssociationStatus: driver.AssociationSuccess}
		m.assocSettle.Begin(domainName, driver.AssociationProcessing, m.now(), m.opts.SettleDuration(settle.DefaultAssociationSettle))

		out = m.liveAssociation(dd)

		return nil
	})

	return out, err
}

// GetAPIAssociation returns a domain's API association.
func (m *Mock) GetAPIAssociation(_ context.Context, domainName string) (*driver.APIAssociation, error) {
	dd, err := m.getDomain(domainName)
	if err != nil {
		return nil, err
	}

	var out *driver.APIAssociation

	err = m.editDomain(dd, func(dd *domainData) error {
		a := m.liveAssociation(dd)
		if a == nil {
			return notFound("The domain name %s has no API association", domainName)
		}

		out = a

		return nil
	})

	return out, err
}

// DisassociateAPI removes a domain's API association.
func (m *Mock) DisassociateAPI(_ context.Context, domainName string) error {
	dd, err := m.getDomain(domainName)
	if err != nil {
		return err
	}

	return m.editDomain(dd, func(dd *domainData) error {
		if m.liveAssociation(dd) == nil {
			return notFound("The domain name %s has no API association", domainName)
		}

		dd.assoc = nil

		m.assocSettle.Clear(domainName)

		return nil
	})
}
