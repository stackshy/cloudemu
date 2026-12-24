package apigatewayv2

import (
	"context"
	"regexp"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	"github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
)

// VPC link settle windows: a new link is PENDING and a deleted one DELETING for
// this long when async settling is on; otherwise both change state at once.
const (
	vpcLinkCreateSettle = 2 * time.Second
	vpcLinkDeleteSettle = 2 * time.Second
	vpcLinkVersion      = "V2"
	msgVpcLinkNotFound  = "Invalid VPC link identifier specified"
)

var (
	subnetIDRe = regexp.MustCompile(`^subnet-[0-9a-f]{8,17}$`)
	sgIDRe     = regexp.MustCompile(`^sg-[0-9a-f]{8,17}$`)
)

// vpcLinkRecord is a stored VPC link. DeleteAfter is set while the link is
// DELETING; it is runtime state and not part of a snapshot.
type vpcLinkRecord struct {
	Link        driver.VpcLink `json:"link"`
	DeleteAfter time.Time      `json:"-"`
}

// CreateVpcLink creates a VPC link; it is PENDING until it settles.
func (m *Mock) CreateVpcLink(_ context.Context, in *driver.CreateVpcLinkInput) (*driver.VpcLink, error) {
	if err := validateVpcLinkInput(in); err != nil {
		return nil, err
	}

	link := driver.VpcLink{
		VpcLinkID: genID(), Name: in.Name, SecurityGroupIDs: append([]string{}, in.SecurityGroupIDs...),
		SubnetIDs: append([]string{}, in.SubnetIDs...), Tags: copyStrMap(in.Tags),
		CreatedDate: m.now(), VpcLinkStatus: driver.VpcLinkAvailable, VpcLinkVersion: vpcLinkVersion,
	}

	m.acctMu.Lock()
	defer m.acctMu.Unlock()

	m.vpcLinks[link.VpcLinkID] = &vpcLinkRecord{Link: link}
	m.vpcSettle.Begin(link.VpcLinkID, driver.VpcLinkPending, m.opts.Clock.Now(), m.opts.SettleDuration(vpcLinkCreateSettle))

	return m.observeVpcLink(m.vpcLinks[link.VpcLinkID]), nil
}

func validateVpcLinkInput(in *driver.CreateVpcLinkInput) error {
	if in.Name == "" || len(in.Name) > maxNameLen {
		return badRequest("Name must be between 1 and %d characters", maxNameLen)
	}

	if len(in.SubnetIDs) == 0 {
		return badRequest("SubnetIds is required and must contain at least one subnet")
	}

	if err := validateIDs("subnet", in.SubnetIDs, subnetIDRe); err != nil {
		return err
	}

	if err := validateIDs("security group", in.SecurityGroupIDs, sgIDRe); err != nil {
		return err
	}

	return validateTags(in.Tags)
}

// validateIDs requires every id to match re and rejects duplicates.
func validateIDs(kind string, ids []string, re *regexp.Regexp) error {
	seen := map[string]bool{}

	for _, id := range ids {
		if !re.MatchString(id) {
			return badRequest("Invalid %s id specified: %s", kind, id)
		}

		if seen[id] {
			return badRequest("Duplicate %s id specified: %s", kind, id)
		}

		seen[id] = true
	}

	return nil
}

// observeVpcLink renders a record with its settle window applied. acctMu must be held.
func (m *Mock) observeVpcLink(rec *vpcLinkRecord) *driver.VpcLink {
	out := rec.Link
	out.SecurityGroupIDs = append([]string{}, rec.Link.SecurityGroupIDs...)
	out.SubnetIDs = append([]string{}, rec.Link.SubnetIDs...)
	out.Tags = copyStrMap(rec.Link.Tags)

	if !rec.DeleteAfter.IsZero() {
		out.VpcLinkStatus = driver.VpcLinkDeleting
		return &out
	}

	out.VpcLinkStatus = m.vpcSettle.State(rec.Link.VpcLinkID, m.opts.Clock.Now(), driver.VpcLinkAvailable)
	if out.VpcLinkStatus == driver.VpcLinkPending {
		out.VpcLinkStatusMsg = "VPC link is being created"
	} else {
		out.VpcLinkStatusMsg = "VPC link is ready to route traffic"
	}

	return &out
}

// reapVpcLinks drops links whose deletion window has passed. acctMu must be held for writing.
func (m *Mock) reapVpcLinks() {
	now := m.opts.Clock.Now()

	for id, rec := range m.vpcLinks {
		if !rec.DeleteAfter.IsZero() && !now.Before(rec.DeleteAfter) {
			delete(m.vpcLinks, id)
			m.vpcSettle.Clear(id)
		}
	}
}

// GetVpcLink returns one VPC link.
func (m *Mock) GetVpcLink(_ context.Context, id string) (*driver.VpcLink, error) {
	m.acctMu.Lock()
	defer m.acctMu.Unlock()

	m.reapVpcLinks()

	rec, ok := m.vpcLinks[id]
	if !ok {
		return nil, cerrors.New(cerrors.NotFound, msgVpcLinkNotFound)
	}

	return m.observeVpcLink(rec), nil
}

// GetVpcLinks lists one page of VPC links, ordered by id.
func (m *Mock) GetVpcLinks(_ context.Context, page *driver.PageInput) ([]driver.VpcLink, string, error) {
	m.acctMu.Lock()
	m.reapVpcLinks()

	all := make([]driver.VpcLink, 0, len(m.vpcLinks))
	for _, rec := range m.vpcLinks {
		all = append(all, *m.observeVpcLink(rec))
	}

	m.acctMu.Unlock()

	return pageOf(all, func(a, b driver.VpcLink) bool { return a.VpcLinkID < b.VpcLinkID }, page)
}

// UpdateVpcLink renames a VPC link.
func (m *Mock) UpdateVpcLink(_ context.Context, id string, in *driver.UpdateVpcLinkInput) (*driver.VpcLink, error) {
	m.acctMu.Lock()
	defer m.acctMu.Unlock()

	m.reapVpcLinks()

	rec, ok := m.vpcLinks[id]
	if !ok {
		return nil, cerrors.New(cerrors.NotFound, msgVpcLinkNotFound)
	}

	if in.Name != nil {
		if *in.Name == "" || len(*in.Name) > maxNameLen {
			return nil, badRequest("Name must be between 1 and %d characters", maxNameLen)
		}

		rec.Link.Name = *in.Name
	}

	return m.observeVpcLink(rec), nil
}

// DeleteVpcLink starts deleting a VPC link. API Gateway does not document a
// block for links that integrations still reference, so none is enforced; the
// integration keeps its dangling connection id.
func (m *Mock) DeleteVpcLink(_ context.Context, id string) error {
	m.acctMu.Lock()
	defer m.acctMu.Unlock()

	m.reapVpcLinks()

	rec, ok := m.vpcLinks[id]
	if !ok {
		return cerrors.New(cerrors.NotFound, msgVpcLinkNotFound)
	}

	window := m.opts.SettleDuration(vpcLinkDeleteSettle)
	if window <= 0 {
		delete(m.vpcLinks, id)
		m.vpcSettle.Clear(id)

		return nil
	}

	rec.DeleteAfter = m.opts.Clock.Now().Add(window)

	return nil
}

// vpcLinkExists reports whether a live (non-deleting) VPC link has this id.
func (m *Mock) vpcLinkExists(id string) bool {
	m.acctMu.RLock()
	defer m.acctMu.RUnlock()

	rec, ok := m.vpcLinks[id]

	return ok && rec.DeleteAfter.IsZero()
}

// checkConnection validates the VPC link wiring of an integration.
func (m *Mock) checkConnection(ig *driver.Integration) error {
	switch ig.ConnectionType {
	case driver.ConnectionInternet:
		if ig.ConnectionID != "" {
			return badRequest("ConnectionId is only supported for the VPC_LINK connection type")
		}
	case driver.ConnectionVpcLink:
		if ig.ConnectionID == "" {
			return badRequest("ConnectionId is required for the VPC_LINK connection type")
		}

		if !m.vpcLinkExists(ig.ConnectionID) {
			return badRequest("Invalid VPC link identifier specified %s", ig.ConnectionID)
		}
	default:
		return badRequest("Invalid connection type specified: %s", ig.ConnectionType)
	}

	return nil
}

func (m *Mock) snapshotAccount() (links map[string]*vpcLinkRecord, domains map[string]*domainRecord) {
	m.acctMu.RLock()
	defer m.acctMu.RUnlock()

	if len(m.vpcLinks) > 0 {
		links = make(map[string]*vpcLinkRecord, len(m.vpcLinks))

		for id, rec := range m.vpcLinks {
			cp := *rec
			cp.Link = *m.observeVpcLink(rec)
			links[id] = &cp
		}
	}

	if len(m.domains) > 0 {
		domains = make(map[string]*domainRecord, len(m.domains))

		for name, rec := range m.domains {
			domains[name] = copyDomainRecord(rec)
		}
	}

	return links, domains
}

// restoreAccount replaces the account-level state with the snapshot's.
func (m *Mock) restoreAccount(links map[string]*vpcLinkRecord, domains map[string]*domainRecord) {
	m.acctMu.Lock()
	defer m.acctMu.Unlock()

	m.vpcLinks = make(map[string]*vpcLinkRecord, len(links))
	m.vpcSettle = settle.NewSet()
	m.domains = make(map[string]*domainRecord, len(domains))

	for id, rec := range links {
		m.vpcLinks[id] = rec
	}

	for name, rec := range domains {
		m.domains[name] = rec
	}
}
