// Package identity provides an in-memory mock implementation of OCI Identity.
package identity

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/ocierr"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Compile-time check that Mock implements the portable driver. The three
// OCI-shaped capabilities live in server/oci/identity and are checked there.
var _ driver.IAM = (*Mock)(nil)

const (
	timeFormat      = time.RFC3339
	lifecycleActive = "ACTIVE"
	defaultPath     = "/"
	// maxNameLength is the limit OCI puts on an identity resource name.
	maxNameLength = 100
)

// OCI resource type segments, as they appear inside an OCID.
const (
	kindUser         = "user"
	kindGroup        = "group"
	kindMembership   = "usergroupmembership"
	kindPolicy       = "policy"
	kindCompartment  = "compartment"
	kindDynamicGroup = "dynamicgroup"
	kindCredential   = "credential"
)

// principal is an OCI user or group; the two carry identical attributes.
type principal struct {
	ID           string
	Name         string
	Description  string
	TimeCreated  string
	Scope        scope.Scope
	FreeformTags map[string]string
}

// membership binds a user to a group and is addressable in its own right.
type membership struct {
	ID          string
	UserID      string
	GroupID     string
	TimeCreated string
	Scope       scope.Scope
}

// dynamicGroup backs the portable driver's roles: it is the OCI resource that
// grants an identity to something other than a user, via a matching rule.
type dynamicGroup struct {
	ID           string
	Name         string
	Description  string
	MatchingRule string
	TimeCreated  string
	Scope        scope.Scope
	FreeformTags map[string]string
}

// authToken backs the portable driver's access keys.
type authToken struct {
	ID          string
	UserName    string
	Token       string
	TimeCreated string
}

// Mock is an in-memory mock implementation of the OCI Identity service.
type Mock struct {
	// mu covers operations that span more than one store or a whole one: a
	// name check and the write after it, a user and its memberships, and
	// Evaluate, which walks policies and compartments together.
	mu sync.RWMutex

	users         *memstore.Store[*principal]
	groups        *memstore.Store[*principal]
	memberships   *memstore.Store[*membership]
	policies      *memstore.Store[*policy]
	compartments  *memstore.Store[*compartment]
	dynamicGroups *memstore.Store[*dynamicGroup]
	authTokens    *memstore.Store[*authToken]
	apiKeys       *memstore.Store[*apiKey]

	opts *config.Options

	// holders are the services whose resources keep a compartment.
	holders *containers.Registry

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates a new OCI Identity mock with the given configuration options.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	m := &Mock{
		writes:        writes,
		users:         memstore.New[*principal](counted),
		groups:        memstore.New[*principal](counted),
		memberships:   memstore.New[*membership](counted),
		policies:      memstore.New[*policy](counted),
		compartments:  memstore.New[*compartment](counted),
		dynamicGroups: memstore.New[*dynamicGroup](counted),
		authTokens:    memstore.New[*authToken](counted),
		apiKeys:       memstore.New[*apiKey](counted),
		opts:          opts,
		holders:       containers.NewRegistry(containers.BlockIfNonEmpty),
	}
	m.holders.Register(m)

	return m
}

// now returns the current time in the format OCI stamps on identity resources.
func (m *Mock) now() string {
	return m.opts.Clock.Now().UTC().Format(timeFormat)
}

// OwnCompartment is the compartment the provider was built with.
func (m *Mock) OwnCompartment() string { return m.opts.CompartmentID }

// compartmentOr falls back to the configured default compartment.
func (m *Mock) compartmentOr(id string) string {
	if id == "" {
		return m.opts.CompartmentID
	}

	return id
}

// validateName enforces OCI's identity naming rule: up to maxNameLength
// characters. A user name may also contain '+' and '@', so an email address
// can be a user name; every other kind allows only letters, digits, hyphens,
// underscores and periods.
func validateName(kind, name string) error {
	if name == "" {
		return cerrors.Newf(cerrors.InvalidArgument, "%s name is required", kind)
	}

	if len(name) > maxNameLength {
		return cerrors.Newf(cerrors.InvalidArgument,
			"%s name %q is longer than %d characters", kind, name, maxNameLength)
	}

	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '-', r == '_', r == '.':
		case kind == kindUser && (r == '+' || r == '@'):
		default:
			return cerrors.Newf(cerrors.InvalidArgument,
				"%s name %q may contain only %s", kind, name, allowedNameChars(kind))
		}
	}

	return nil
}

// allowedNameChars lists the characters OCI permits in a name of the given
// kind, as named in the InvalidParameter message.
func allowedNameChars(kind string) string {
	if kind == kindUser {
		return "letters, digits, hyphens, underscores, periods, plus signs and at signs"
	}

	return "letters, digits, hyphens, underscores and periods"
}

// createPrincipal records a user or group. Names are unique per tenancy, as in
// real OCI: a user name among users, and a group name among both user groups
// and dynamic groups.
func (m *Mock) createPrincipal(
	store *memstore.Store[*principal], kind string, spec driver.OCIPrincipalSpec,
) (*driver.OCIPrincipalInfo, error) {
	if err := validateName(kind, spec.Name); err != nil {
		return nil, err
	}

	if _, found := findByName(store, spec.Name); found {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "%s %q already exists", kind, spec.Name)
	}

	// OCI makes a group name unique across user groups and dynamic groups.
	if kind == kindGroup {
		if _, found := m.dynamicGroupNamed(spec.Name); found {
			return nil, cerrors.Newf(cerrors.AlreadyExists, "a dynamic group named %q already exists", spec.Name)
		}
	}

	id := cmp.Or(spec.ID, idgen.GlobalOCID(kind, m.opts.Realm))
	if store.Has(id) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "%s %q already exists", kind, id)
	}

	p := &principal{
		ID:           id,
		Name:         spec.Name,
		Description:  spec.Description,
		TimeCreated:  m.now(),
		Scope:        scope.Scope{Compartment: m.compartmentOr(spec.CompartmentID)},
		FreeformTags: copyTags(spec.FreeformTags),
	}
	store.Set(p.ID, p)

	return toPrincipalInfo(p), nil
}

// getPrincipal looks a user or group up by OCID.
func getPrincipal(store *memstore.Store[*principal], kind, id string) (*driver.OCIPrincipalInfo, error) {
	p, ok := store.Get(id)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "%s %q not found", kind, id)
	}

	return toPrincipalInfo(p), nil
}

// listPrincipals returns the users or groups in one compartment.
func listPrincipals(store *memstore.Store[*principal], compartmentID string) []driver.OCIPrincipalInfo {
	filter := scope.Scope{Compartment: compartmentID}
	all := store.SortedValues()
	out := make([]driver.OCIPrincipalInfo, 0, len(all))

	for _, p := range all {
		if p.Scope.Matches(filter) {
			out = append(out, *toPrincipalInfo(p))
		}
	}

	return out
}

// updatePrincipal applies the mutable fields of a user or group.
func updatePrincipal(
	store *memstore.Store[*principal], kind, id string, upd driver.OCIUpdate,
) (*driver.OCIPrincipalInfo, error) {
	var out *driver.OCIPrincipalInfo

	if !store.Update(id, func(p *principal) *principal {
		if upd.Description != "" {
			p.Description = upd.Description
		}

		if upd.FreeformTags != nil {
			p.FreeformTags = copyTags(upd.FreeformTags)
		}

		out = toPrincipalInfo(p)

		return p
	}) {
		return nil, cerrors.Newf(cerrors.NotFound, "%s %q not found", kind, id)
	}

	return out, nil
}

// findByName returns the first principal with the given name. OCI user and
// group names are unique per tenancy regardless of case, and policy statements
// match them the same way.
func findByName(store *memstore.Store[*principal], name string) (*principal, bool) {
	for _, p := range store.SortedValues() {
		if strings.EqualFold(p.Name, name) {
			return p, true
		}
	}

	return nil, false
}

func toPrincipalInfo(p *principal) *driver.OCIPrincipalInfo {
	return &driver.OCIPrincipalInfo{
		ID:             p.ID,
		CompartmentID:  p.Scope.Compartment,
		Name:           p.Name,
		Description:    p.Description,
		TimeCreated:    p.TimeCreated,
		LifecycleState: lifecycleActive,
		FreeformTags:   copyTags(p.FreeformTags),
	}
}

func toMembershipInfo(mem *membership) *driver.OCIMembershipInfo {
	return &driver.OCIMembershipInfo{
		ID:             mem.ID,
		CompartmentID:  mem.Scope.Compartment,
		UserID:         mem.UserID,
		GroupID:        mem.GroupID,
		TimeCreated:    mem.TimeCreated,
		LifecycleState: lifecycleActive,
	}
}

// copyTags creates a shallow copy of a tags map.
func copyTags(tags map[string]string) map[string]string {
	out := make(map[string]string, len(tags))
	for k, v := range tags {
		out[k] = v
	}

	return out
}

// CreateOCIUser creates a compartment-scoped user.
func (m *Mock) CreateOCIUser(_ context.Context, spec driver.OCIPrincipalSpec) (*driver.OCIPrincipalInfo, error) {
	if err := ocierr.RequireCompartment(spec.CompartmentID); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	return m.createPrincipal(m.users, kindUser, spec)
}

// GetOCIUser returns the user with the given OCID.
func (m *Mock) GetOCIUser(_ context.Context, id string) (*driver.OCIPrincipalInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return getPrincipal(m.users, kindUser, id)
}

// ListOCIUsers returns the users in one compartment.
func (m *Mock) ListOCIUsers(_ context.Context, compartmentID string) ([]driver.OCIPrincipalInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return listPrincipals(m.users, compartmentID), nil
}

// UpdateOCIUser applies the mutable fields of a user.
func (m *Mock) UpdateOCIUser(
	_ context.Context, id string, upd driver.OCIUpdate,
) (*driver.OCIPrincipalInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return updatePrincipal(m.users, kindUser, id, upd)
}

// DeleteOCIUser deletes a user. A user who is still in a group stays.
func (m *Mock) DeleteOCIUser(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.deleteUser(id)
}

// deleteUser deletes a user and its API keys. Callers hold m.mu.
// https://docs.oracle.com/en-us/iaas/api/#/en/identity/latest/User/DeleteUser
func (m *Mock) deleteUser(id string) error {
	if !m.users.Has(id) {
		return cerrors.Newf(cerrors.NotFound, "user %q not found", id)
	}

	if m.hasMembership(func(mem *membership) bool { return mem.UserID == id }) {
		return cerrors.Newf(cerrors.FailedPrecondition, "user %q is still in a group; remove the user from its groups first", id)
	}

	m.users.Delete(id)
	m.dropAPIKeys(id)

	return nil
}

// CreateOCIGroup creates a compartment-scoped group.
func (m *Mock) CreateOCIGroup(_ context.Context, spec driver.OCIPrincipalSpec) (*driver.OCIPrincipalInfo, error) {
	if err := ocierr.RequireCompartment(spec.CompartmentID); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	return m.createPrincipal(m.groups, kindGroup, spec)
}

// GetOCIGroup returns the group with the given OCID.
func (m *Mock) GetOCIGroup(_ context.Context, id string) (*driver.OCIPrincipalInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return getPrincipal(m.groups, kindGroup, id)
}

// ListOCIGroups returns the groups in one compartment.
func (m *Mock) ListOCIGroups(_ context.Context, compartmentID string) ([]driver.OCIPrincipalInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return listPrincipals(m.groups, compartmentID), nil
}

// UpdateOCIGroup applies the mutable fields of a group.
func (m *Mock) UpdateOCIGroup(
	_ context.Context, id string, upd driver.OCIUpdate,
) (*driver.OCIPrincipalInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return updatePrincipal(m.groups, kindGroup, id, upd)
}

// DeleteOCIGroup deletes a group. A group with members stays.
func (m *Mock) DeleteOCIGroup(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.deleteGroup(id)
}

// deleteGroup deletes an empty group. Callers hold m.mu.
// https://docs.oracle.com/en-us/iaas/api/#/en/identity/latest/Group/DeleteGroup
func (m *Mock) deleteGroup(id string) error {
	if !m.groups.Has(id) {
		return cerrors.Newf(cerrors.NotFound, "group %q not found", id)
	}

	if m.hasMembership(func(mem *membership) bool { return mem.GroupID == id }) {
		return cerrors.Newf(cerrors.FailedPrecondition, "group %q still has members; remove them first", id)
	}

	m.groups.Delete(id)

	return nil
}

// CreateOCIGroupMembership adds a user to a group.
func (m *Mock) CreateOCIGroupMembership(_ context.Context, userID, groupID string) (*driver.OCIMembershipInfo, error) {
	if userID == "" || groupID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "userId and groupId are required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	return m.createMembership(userID, groupID)
}

// createMembership binds a user to a group. Callers hold m.mu.
func (m *Mock) createMembership(userID, groupID string) (*driver.OCIMembershipInfo, error) {
	if !m.users.Has(userID) {
		return nil, cerrors.Newf(cerrors.NotFound, "user %q not found", userID)
	}

	g, ok := m.groups.Get(groupID)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "group %q not found", groupID)
	}

	if mem, found := m.findMembership(userID, groupID); found {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "user %q is already a member of group %q: %s",
			userID, groupID, mem.ID)
	}

	mem := &membership{
		ID:          idgen.GlobalOCID(kindMembership, m.opts.Realm),
		UserID:      userID,
		GroupID:     groupID,
		TimeCreated: m.now(),
		Scope:       g.Scope,
	}
	m.memberships.Set(mem.ID, mem)

	return toMembershipInfo(mem), nil
}

// GetOCIGroupMembership returns the membership with the given OCID.
func (m *Mock) GetOCIGroupMembership(_ context.Context, id string) (*driver.OCIMembershipInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	mem, ok := m.memberships.Get(id)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "user group membership %q not found", id)
	}

	return toMembershipInfo(mem), nil
}

// ListOCIGroupMemberships returns the memberships in one compartment, narrowed
// by user or group when either is given.
func (m *Mock) ListOCIGroupMemberships(
	_ context.Context, compartmentID, userID, groupID string,
) ([]driver.OCIMembershipInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	filter := scope.Scope{Compartment: compartmentID}
	all := m.memberships.SortedValues()
	out := make([]driver.OCIMembershipInfo, 0, len(all))

	for _, mem := range all {
		switch {
		case !mem.Scope.Matches(filter):
		case userID != "" && mem.UserID != userID:
		case groupID != "" && mem.GroupID != groupID:
		default:
			out = append(out, *toMembershipInfo(mem))
		}
	}

	return out, nil
}

// DeleteOCIGroupMembership removes a user from a group.
func (m *Mock) DeleteOCIGroupMembership(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.deleteMembership(id)
}

// deleteMembership removes a user from a group. Callers hold m.mu.
func (m *Mock) deleteMembership(id string) error {
	if !m.memberships.Delete(id) {
		return cerrors.Newf(cerrors.NotFound, "user group membership %q not found", id)
	}

	return nil
}

// findMembership returns the membership binding a user to a group.
func (m *Mock) findMembership(userID, groupID string) (*membership, bool) {
	for _, mem := range m.memberships.SortedValues() {
		if mem.UserID == userID && mem.GroupID == groupID {
			return mem, true
		}
	}

	return nil, false
}

// hasMembership reports whether a membership matches the predicate. Callers
// hold m.mu.
func (m *Mock) hasMembership(match func(*membership) bool) bool {
	return slices.ContainsFunc(m.memberships.SortedValues(), match)
}

// groupNamesFor returns the names of the groups a user belongs to.
func (m *Mock) groupNamesFor(userID string) []string {
	var names []string

	for _, mem := range m.memberships.SortedValues() {
		if mem.UserID != userID {
			continue
		}

		if g, ok := m.groups.Get(mem.GroupID); ok {
			names = append(names, g.Name, g.ID)
		}
	}

	return names
}

// checkCompartmentSpec refuses a compartment without a parent or description.
func checkCompartmentSpec(spec *driver.OCICompartmentSpec) error {
	if err := ocierr.RequireCompartment(spec.ParentID); err != nil {
		return err
	}

	return ocierr.Required("description", strings.TrimSpace(spec.Description))
}

// checkDynamicGroupSpec refuses a dynamic group without a compartment or a
// matching rule.
func checkDynamicGroupSpec(spec *driver.OCIDynamicGroupSpec) error {
	if err := ocierr.RequireCompartment(spec.CompartmentID); err != nil {
		return err
	}

	return ocierr.Required("matchingRule", strings.TrimSpace(spec.MatchingRule))
}

// checkCompartmentState refuses a lifecycle state OCI does not have. Case does
// not matter, and empty selects every state.
func checkCompartmentState(state string) error {
	states := []string{"CREATING", "ACTIVE", "INACTIVE", "DELETING", "DELETED"}

	if state == "" || slices.Contains(states, strings.ToUpper(state)) {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument, "lifecycleState %s is not one of %s", state, strings.Join(states, ", "))
}
