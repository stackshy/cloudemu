package databricks

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

var _ driver.Identities = (*Mock)(nil)

const directMember = "direct"

// CreatePrincipal adds a user, group or service principal to a workspace.
//
//nolint:gocritic // p matches the driver interface; copied once on entry.
func (m *Mock) CreatePrincipal(_ context.Context, workspaceID string, p driver.Principal) (*driver.Principal, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	m.scimMu.Lock()
	defer m.scimMu.Unlock()

	if p.Kind == driver.PrincipalServicePrincipal {
		p.ApplicationID = cmp.Or(p.ApplicationID, idgen.UUID())
	}

	p.ID = ""
	if err := m.checkPrincipal(ws, &p); err != nil {
		return nil, err
	}

	p.ID = strconv.FormatInt(m.scimSeq.Add(1), 10)
	m.principals.Set(ws.key(p.ID), storedPrincipal(&p))

	return m.viewPrincipal(ws, &p), nil
}

// GetPrincipal returns a user, group or service principal by id.
func (m *Mock) GetPrincipal(_ context.Context, workspaceID string, kind driver.PrincipalKind, id string) (*driver.Principal, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	p, err := m.principal(ws, kind, id)
	if err != nil {
		return nil, err
	}

	return m.viewPrincipal(ws, p), nil
}

// ListPrincipals returns the principals of a kind in the order they were made.
func (m *Mock) ListPrincipals(_ context.Context, workspaceID string, kind driver.PrincipalKind) ([]driver.Principal, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	all := m.principalsOf(ws)
	out := []driver.Principal{}

	for _, p := range all {
		if p.Kind == kind {
			out = append(out, *joinPrincipal(p, all))
		}
	}

	return out, nil
}

// ReplacePrincipal overwrites a user, group or service principal.
//
//nolint:gocritic // p matches the driver interface; copied once on entry.
func (m *Mock) ReplacePrincipal(_ context.Context, workspaceID string, p driver.Principal) (*driver.Principal, error) {
	return m.changePrincipal(workspaceID, p.Kind, p.ID, func(cur *driver.Principal) error {
		p.UserName = cmp.Or(p.UserName, cur.UserName)
		p.ApplicationID = cmp.Or(p.ApplicationID, cur.ApplicationID)
		*cur = p

		return nil
	})
}

// PatchPrincipal changes attributes of a user, group or service principal.
func (m *Mock) PatchPrincipal(
	_ context.Context, workspaceID string, kind driver.PrincipalKind, id string, changes []driver.PrincipalChange,
) (*driver.Principal, error) {
	return m.changePrincipal(workspaceID, kind, id, func(p *driver.Principal) error {
		for i := range changes {
			if err := applyChange(p, &changes[i]); err != nil {
				return err
			}
		}

		return nil
	})
}

// DeletePrincipal deletes a principal and takes it out of its groups.
func (m *Mock) DeletePrincipal(_ context.Context, workspaceID string, kind driver.PrincipalKind, id string) error {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return err
	}
	defer done()

	m.scimMu.Lock()
	defer m.scimMu.Unlock()

	if _, err := m.principal(ws, kind, id); err != nil {
		return err
	}

	m.principals.Delete(ws.key(id))

	for _, g := range m.principalsOf(ws) {
		if hasValue(g.Members, id) {
			g.Members = withoutValues(g.Members, []driver.PrincipalValue{{Value: id}})
			m.principals.Set(ws.key(g.ID), storedPrincipal(g))
		}
	}

	return nil
}

func (m *Mock) changePrincipal(
	workspaceID string, kind driver.PrincipalKind, id string, change func(*driver.Principal) error,
) (*driver.Principal, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	m.scimMu.Lock()
	defer m.scimMu.Unlock()

	cur, err := m.principal(ws, kind, id)
	if err != nil {
		return nil, err
	}

	next := clonePrincipal(cur)
	if err := change(next); err != nil {
		return nil, err
	}

	if err := m.checkPrincipal(ws, next); err != nil {
		return nil, err
	}

	m.principals.Set(ws.key(id), storedPrincipal(next))

	return m.viewPrincipal(ws, next), nil
}

func (m *Mock) principal(ws workspaceKey, kind driver.PrincipalKind, id string) (*driver.Principal, error) {
	p, ok := m.principals.Get(ws.key(id))
	if !ok || p.Kind != kind {
		return nil, errors.Newf(errors.NotFound, "%s %s does not exist", kind, id)
	}

	return p, nil
}

// checkPrincipal rejects a principal without a name and one whose name another
// principal of its kind has.
func (m *Mock) checkPrincipal(ws workspaceKey, p *driver.Principal) error {
	name, taken := uniqueName(p)
	if name == "" {
		return errors.Newf(errors.InvalidArgument, "a %s needs a name", p.Kind)
	}

	for _, other := range m.principalsOf(ws) {
		if got, _ := uniqueName(other); other.Kind == p.Kind && other.ID != p.ID && strings.EqualFold(got, name) {
			return errors.Newf(errors.AlreadyExists, "%s %s already exists.", taken, name)
		}
	}

	return nil
}

// uniqueName returns the attribute that no two principals of a kind share, and
// how Databricks names it when they would.
func uniqueName(p *driver.Principal) (value, label string) {
	switch p.Kind {
	case driver.PrincipalUser:
		return p.UserName, "User with username"
	case driver.PrincipalServicePrincipal:
		return p.ApplicationID, "Service principal with application ID"
	case driver.PrincipalGroup:
		return p.DisplayName, "Group with name"
	default:
		return "", ""
	}
}

// principalsOf returns every principal of a workspace, oldest first.
func (m *Mock) principalsOf(ws workspaceKey) []*driver.Principal {
	out := []*driver.Principal{}

	rangeWorkspace(m.principals, ws, func(_ string, p *driver.Principal) { out = append(out, clonePrincipal(p)) })

	// Ids are numbers without leading zeros.
	slices.SortFunc(out, func(a, b *driver.Principal) int {
		return cmp.Or(cmp.Compare(len(a.ID), len(b.ID)), cmp.Compare(a.ID, b.ID))
	})

	return out
}

func (m *Mock) viewPrincipal(ws workspaceKey, p *driver.Principal) *driver.Principal {
	return joinPrincipal(p, m.principalsOf(ws))
}

// joinPrincipal returns a copy of p with the names of its members and with the
// groups of all that hold it.
func joinPrincipal(p *driver.Principal, all []*driver.Principal) *driver.Principal {
	p = clonePrincipal(p)

	for _, other := range all {
		if i := slices.IndexFunc(p.Members, func(v driver.PrincipalValue) bool { return v.Value == other.ID }); i >= 0 {
			p.Members[i].Display, p.Members[i].Kind = cmp.Or(other.DisplayName, other.UserName), other.Kind
		}

		if hasValue(other.Members, p.ID) {
			p.Groups = append(p.Groups, driver.PrincipalValue{
				Value: other.ID, Display: other.DisplayName, Type: directMember, Kind: driver.PrincipalGroup,
			})
		}
	}

	return p
}

// storedPrincipal returns the copy of p to keep: without its groups, which are
// read from the groups, and without entries that name nothing.
func storedPrincipal(p *driver.Principal) *driver.Principal {
	p = clonePrincipal(p)
	p.Groups = nil

	for _, list := range []*[]driver.PrincipalValue{&p.Emails, &p.Entitlements, &p.Roles, &p.Members} {
		*list = withValues(nil, *list)
	}

	return p
}

func clonePrincipal(p *driver.Principal) *driver.Principal {
	out := *p
	out.Emails, out.Entitlements = slices.Clone(p.Emails), slices.Clone(p.Entitlements)
	out.Roles, out.Members, out.Groups = slices.Clone(p.Roles), slices.Clone(p.Members), slices.Clone(p.Groups)

	return &out
}

func applyChange(p *driver.Principal, c *driver.PrincipalChange) error {
	if list := listAttribute(p, c.Attribute); list != nil {
		switch {
		case c.Op == driver.PrincipalAdd:
			*list = withValues(*list, c.Values)
		case c.Op == driver.PrincipalReplace:
			*list = withValues(nil, c.Values)
		case len(c.Values) == 0:
			*list = nil
		default:
			*list = withoutValues(*list, c.Values)
		}

		return nil
	}

	text := c.Text
	if c.Op == driver.PrincipalRemove {
		text = ""
	}

	if strings.EqualFold(c.Attribute, "active") {
		p.Active = strings.EqualFold(text, "true")

		return nil
	}

	field := textAttribute(p, c.Attribute)
	if field == nil {
		return errors.Newf(errors.InvalidArgument, "attribute %s of a %s cannot be changed", c.Attribute, p.Kind)
	}

	*field = text

	return nil
}

// SCIM compares attribute names without case.

func listAttribute(p *driver.Principal, attribute string) *[]driver.PrincipalValue {
	switch strings.ToLower(attribute) {
	case "emails":
		return &p.Emails
	case "entitlements":
		return &p.Entitlements
	case "roles":
		return &p.Roles
	case "members":
		if p.Kind == driver.PrincipalGroup {
			return &p.Members
		}
	}

	return nil
}

func textAttribute(p *driver.Principal, attribute string) *string {
	switch strings.ToLower(attribute) {
	case "displayname":
		return &p.DisplayName
	case "externalid":
		return &p.ExternalID
	case "username":
		return &p.UserName
	case "applicationid":
		return &p.ApplicationID
	case "name.givenname":
		return &p.GivenName
	case "name.familyname":
		return &p.FamilyName
	default:
		return nil
	}
}

func hasValue(list []driver.PrincipalValue, value string) bool {
	return slices.ContainsFunc(list, func(v driver.PrincipalValue) bool { return v.Value == value })
}

// withValues returns list with the values it does not hold yet.
func withValues(list, more []driver.PrincipalValue) []driver.PrincipalValue {
	list = slices.Clone(list)

	for _, v := range more {
		if v.Value != "" && !hasValue(list, v.Value) {
			list = append(list, v)
		}
	}

	return list
}

func withoutValues(list, gone []driver.PrincipalValue) []driver.PrincipalValue {
	return slices.DeleteFunc(slices.Clone(list), func(v driver.PrincipalValue) bool { return hasValue(gone, v.Value) })
}
