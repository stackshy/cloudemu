package cosmosdb

import (
	"regexp"
	"sort"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Cosmos SQL RBAC role types.
const (
	RoleTypeBuiltIn = "BuiltInRole"
	RoleTypeCustom  = "CustomRole"

	builtInDataReaderID      = "00000000-0000-0000-0000-000000000001"
	builtInDataContributorID = "00000000-0000-0000-0000-000000000002"

	roleDefinitionsSegment = "/sqlRoleDefinitions/"
)

var guidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// RolePermission is one permission block of a role definition.
type RolePermission struct {
	DataActions    []string `json:"dataActions,omitempty"`
	NotDataActions []string `json:"notDataActions,omitempty"`
}

// RoleDefinition is a Cosmos SQL data-plane role definition.
type RoleDefinition struct {
	ID               string           `json:"id"`
	RoleName         string           `json:"roleName"`
	Type             string           `json:"type"`
	AssignableScopes []string         `json:"assignableScopes"`
	Permissions      []RolePermission `json:"permissions"`
}

// RoleAssignment binds a principal to a role definition at a scope.
type RoleAssignment struct {
	ID               string `json:"id"`
	RoleDefinitionID string `json:"roleDefinitionId"`
	Scope            string `json:"scope"`
	PrincipalID      string `json:"principalId"`
}

// builtInRoles returns the two built-in data-plane roles every account has.
// accountID is the account's ARM resource id, the roles' assignable scope.
func builtInRoles(accountID string) []RoleDefinition {
	const (
		readMetadata = "Microsoft.DocumentDB/databaseAccounts/readMetadata"
		containers   = "Microsoft.DocumentDB/databaseAccounts/sqlDatabases/containers/"
	)

	return []RoleDefinition{
		{
			ID: builtInDataReaderID, RoleName: "Cosmos DB Built-in Data Reader", Type: RoleTypeBuiltIn,
			AssignableScopes: []string{accountID},
			Permissions: []RolePermission{{DataActions: []string{
				readMetadata, containers + "executeQuery", containers + "readChangeFeed", containers + "items/read",
			}}},
		},
		{
			ID: builtInDataContributorID, RoleName: "Cosmos DB Built-in Data Contributor", Type: RoleTypeBuiltIn,
			AssignableScopes: []string{accountID},
			Permissions:      []RolePermission{{DataActions: []string{readMetadata, containers + "*", containers + "items/*"}}},
		},
	}
}

func builtInRole(accountID, id string) (RoleDefinition, bool) {
	for _, r := range builtInRoles(accountID) {
		if r.ID == id {
			return r, true
		}
	}

	return RoleDefinition{}, false
}

// relScope returns scope relative to the account ("" for the account itself,
// "/dbs/{db}[/colls/{coll}]" below it) and whether it lies inside the
// account. Real Cosmos takes both the full ARM form and the relative form
// ("/", "/dbs/{db}").
func relScope(accountID, scope string) (string, bool) {
	s := strings.TrimSuffix(scope, "/")

	if !strings.HasPrefix(strings.ToLower(s), "/subscriptions/") {
		return s, s == "" || strings.HasPrefix(s, "/dbs/")
	}

	if strings.EqualFold(s, accountID) {
		return "", true
	}

	if strings.HasPrefix(strings.ToLower(s), strings.ToLower(accountID)+"/") {
		return s[len(accountID):], true
	}

	return "", false
}

func inScope(accountID, scope string) bool {
	_, ok := relScope(accountID, scope)

	return ok
}

// PutRoleDefinition creates or replaces a custom role definition of account.
// accountID is the account's ARM id. It reports whether the definition was
// created.
func (s *Meta) PutRoleDefinition(account, accountID string, def *RoleDefinition) (RoleDefinition, bool, error) {
	if _, ok := builtInRole(accountID, def.ID); ok {
		return RoleDefinition{}, false, cerrors.New(cerrors.InvalidArgument, "Built-in role definitions cannot be modified.")
	}

	if err := validateRoleDefinition(accountID, def); err != nil {
		return RoleDefinition{}, false, err
	}

	stored := *def
	stored.Type = RoleTypeCustom

	s.mu.Lock()
	defer s.mu.Unlock()

	defs := s.roleDefs[account]
	if defs == nil {
		defs = make(map[string]RoleDefinition)
		s.roleDefs[account] = defs
	}

	_, existed := defs[def.ID]
	defs[def.ID] = stored

	return stored, !existed, nil
}

func validateRoleDefinition(accountID string, def *RoleDefinition) error {
	if err := validateRoleHeader(def); err != nil {
		return err
	}

	for _, sc := range def.AssignableScopes {
		if !inScope(accountID, sc) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"The assignable scope '%s' is not within the database account '%s'.", sc, accountID)
		}
	}

	for _, p := range def.Permissions {
		if len(p.DataActions) == 0 {
			return cerrors.New(cerrors.InvalidArgument, "Each permission must list at least one data action.")
		}
	}

	return nil
}

// validateRoleHeader checks the id, name, type and that scopes and
// permissions are present.
func validateRoleHeader(def *RoleDefinition) error {
	switch {
	case !guidPattern.MatchString(def.ID):
		return cerrors.Newf(cerrors.InvalidArgument, "The role definition id '%s' is not a valid GUID.", def.ID)
	case def.RoleName == "":
		return cerrors.New(cerrors.InvalidArgument, "The role definition must have a roleName.")
	case def.Type == RoleTypeBuiltIn:
		return cerrors.New(cerrors.InvalidArgument, "Only role definitions of type CustomRole can be created.")
	case def.Type != "" && def.Type != RoleTypeCustom:
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid role definition type '%s'.", def.Type)
	case len(def.AssignableScopes) == 0:
		return cerrors.New(cerrors.InvalidArgument, "The role definition must have at least one assignable scope.")
	case len(def.Permissions) == 0:
		return cerrors.New(cerrors.InvalidArgument, "The role definition must have at least one permission.")
	}

	return nil
}

// GetRoleDefinition returns a built-in or custom role definition.
func (s *Meta) GetRoleDefinition(account, accountID, id string) (RoleDefinition, error) {
	if r, ok := builtInRole(accountID, id); ok {
		return r, nil
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	if r, ok := s.roleDefs[account][id]; ok {
		return r, nil
	}

	return RoleDefinition{}, cerrors.Newf(cerrors.NotFound, "The Sql Role Definition with Id [%s] was not found.", id)
}

// ListRoleDefinitions returns the built-in roles followed by the custom
// roles of account, sorted by id.
func (s *Meta) ListRoleDefinitions(account, accountID string) []RoleDefinition {
	out := builtInRoles(accountID)

	s.mu.RLock()
	custom := make([]RoleDefinition, 0, len(s.roleDefs[account]))

	for _, r := range s.roleDefs[account] {
		custom = append(custom, r)
	}
	s.mu.RUnlock()

	sort.Slice(custom, func(i, j int) bool { return custom[i].ID < custom[j].ID })

	return append(out, custom...)
}

// DeleteRoleDefinition removes a custom role definition.
func (s *Meta) DeleteRoleDefinition(account, accountID, id string) error {
	if _, ok := builtInRole(accountID, id); ok {
		return cerrors.New(cerrors.InvalidArgument, "Built-in role definitions cannot be deleted.")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.roleDefs[account][id]; !ok {
		return cerrors.Newf(cerrors.NotFound, "The Sql Role Definition with Id [%s] was not found.", id)
	}

	delete(s.roleDefs[account], id)

	return nil
}

// PutRoleAssignment creates or replaces a role assignment of account. The
// referenced role definition must belong to the account, and the scope must
// be inside the account and inside one of the role's assignable scopes.
func (s *Meta) PutRoleAssignment(account, accountID string, ra *RoleAssignment) (RoleAssignment, bool, error) {
	if !guidPattern.MatchString(ra.ID) {
		return RoleAssignment{}, false, cerrors.Newf(cerrors.InvalidArgument,
			"The role assignment id '%s' is not a valid GUID.", ra.ID)
	}

	if !guidPattern.MatchString(ra.PrincipalID) {
		return RoleAssignment{}, false, cerrors.Newf(cerrors.InvalidArgument,
			"The principal id '%s' is not a valid GUID.", ra.PrincipalID)
	}

	if !inScope(accountID, ra.Scope) {
		return RoleAssignment{}, false, cerrors.Newf(cerrors.InvalidArgument,
			"The scope '%s' is not within the database account '%s'.", ra.Scope, accountID)
	}

	def, err := s.roleForAssignment(account, accountID, ra.RoleDefinitionID)
	if err != nil {
		return RoleAssignment{}, false, err
	}

	if !scopeAllowed(accountID, def.AssignableScopes, ra.Scope) {
		return RoleAssignment{}, false, cerrors.Newf(cerrors.InvalidArgument,
			"The scope '%s' is not within the assignable scopes of role definition '%s'.", ra.Scope, def.ID)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	as := s.roleAssigns[account]
	if as == nil {
		as = make(map[string]RoleAssignment)
		s.roleAssigns[account] = as
	}

	_, existed := as[ra.ID]
	as[ra.ID] = *ra

	return *ra, !existed, nil
}

// roleForAssignment resolves an assignment's roleDefinitionId, which must be
// the full ARM id of a role definition of this account.
func (s *Meta) roleForAssignment(account, accountID, roleDefinitionID string) (RoleDefinition, error) {
	prefix := strings.ToLower(accountID + roleDefinitionsSegment)
	if !strings.HasPrefix(strings.ToLower(roleDefinitionID), prefix) {
		return RoleDefinition{}, cerrors.Newf(cerrors.InvalidArgument,
			"The role definition id '%s' does not belong to the database account '%s'.", roleDefinitionID, accountID)
	}

	def, err := s.GetRoleDefinition(account, accountID, roleDefinitionID[len(prefix):])
	if err != nil {
		return RoleDefinition{}, cerrors.Newf(cerrors.InvalidArgument,
			"The role definition '%s' does not exist.", roleDefinitionID)
	}

	return def, nil
}

func scopeAllowed(accountID string, assignable []string, scope string) bool {
	target, _ := relScope(accountID, scope)

	for _, a := range assignable {
		base, ok := relScope(accountID, a)
		if ok && (base == "" || target == base || strings.HasPrefix(target, base+"/")) {
			return true
		}
	}

	return false
}

// GetRoleAssignment returns a role assignment.
func (s *Meta) GetRoleAssignment(account, id string) (RoleAssignment, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if ra, ok := s.roleAssigns[account][id]; ok {
		return ra, nil
	}

	return RoleAssignment{}, cerrors.Newf(cerrors.NotFound, "The Sql Role Assignment with Id [%s] was not found.", id)
}

// ListRoleAssignments returns the role assignments of account, sorted by id.
func (s *Meta) ListRoleAssignments(account string) []RoleAssignment {
	s.mu.RLock()
	out := make([]RoleAssignment, 0, len(s.roleAssigns[account]))

	for _, ra := range s.roleAssigns[account] {
		out = append(out, ra)
	}
	s.mu.RUnlock()

	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })

	return out
}

// DeleteRoleAssignment removes a role assignment.
func (s *Meta) DeleteRoleAssignment(account, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.roleAssigns[account][id]; !ok {
		return cerrors.Newf(cerrors.NotFound, "The Sql Role Assignment with Id [%s] was not found.", id)
	}

	delete(s.roleAssigns[account], id)

	return nil
}
