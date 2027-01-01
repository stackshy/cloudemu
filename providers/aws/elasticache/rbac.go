package elasticache

import (
	"context"
	"regexp"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
)

var _ cachedriver.AccessControl = (*Mock)(nil)

const (
	defaultUserID   = "default"
	defaultUserName = "default"
	defaultAccess   = "on ~* +@all"

	statusActive = "active"

	authPassword   = "password"
	authNoPassword = "no-password"
	authIAM        = "iam"
	// authNoPasswordMode is the AuthenticationMode type that asks for a user
	// with no password; users created that way report it back as their type.
	authNoPasswordMode = "no-password-required"

	minRBACEngineVersion = "6.0"
	maxRBACIDLen         = 40
	minPasswordLen       = 16
	maxPasswordLen       = 128
	maxUserPasswords     = 2
	maxUsers             = 1000
	maxUserGroups        = 100
)

var rbacIDPattern = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9]*(-[a-zA-Z0-9]+)*$`)

// accessTokens are the prefixes/keywords an ACL access string may contain.
var accessKeywords = map[string]bool{ //nolint:gochecknoglobals // static lookup table
	"on": true, "off": true, "nopass": true, "resetpass": true, "allkeys": true, "allchannels": true,
	"allcommands": true, "nocommands": true, "reset": true, "resetkeys": true, "resetchannels": true,
	"clearselectors": true,
}

var accessPrefixes = []string{"~", "%R~", "%W~", "%RW~", "&", "+", "-", "("} //nolint:gochecknoglobals // static lookup table

// newUserStore returns the user store seeded with the built-in default user.
func newUserStore() *memstore.Store[cachedriver.User] {
	st := memstore.New[cachedriver.User]()
	st.Set(defaultUserID, cachedriver.User{
		ID: defaultUserID, Name: defaultUserName, Engine: engineRedis, AccessString: defaultAccess,
		Status: statusActive, AuthType: authNoPassword, MinimumEngineVersion: minRBACEngineVersion,
	})

	return st
}

func (m *Mock) rbacARN(region, kind, id string) string {
	return "arn:aws:elasticache:" + region + ":" + m.opts.AccountID + ":" + kind + ":" + id
}

func normalizeRBACEngine(engine string) (string, error) {
	e := strings.ToLower(engine)
	if e != engineRedis && e != engineValkey {
		return "", invalidValue("Invalid value for Engine: %s", engine)
	}

	return e, nil
}

func validateRBACID(field, id string) error {
	if len(id) > maxRBACIDLen || !rbacIDPattern.MatchString(id) {
		return invalidValue("Invalid value for %s: %q", field, id)
	}

	return nil
}

func validateAccessString(access string) error {
	toks := strings.Fields(access)
	if len(toks) == 0 {
		return invalidValue("AccessString must not be blank")
	}

	for _, t := range toks {
		if accessKeywords[strings.ToLower(t)] || accessAllowedPrefix(t) {
			continue
		}

		return invalidValue("Invalid AccessString token: %s", t)
	}

	return nil
}

func accessAllowedPrefix(t string) bool {
	for _, p := range accessPrefixes {
		if strings.HasPrefix(t, p) {
			return true
		}
	}

	return false
}

func validatePasswords(pw []string) error {
	if len(pw) > maxUserPasswords {
		return invalidValue("a user can have at most %d passwords", maxUserPasswords)
	}

	for _, p := range pw {
		if len(p) < minPasswordLen || len(p) > maxPasswordLen || strings.ContainsAny(p, "\"/@ ") {
			return invalidValue("passwords must be %d-%d printable characters without space, \", / or @", minPasswordLen, maxPasswordLen)
		}
	}

	return nil
}

// resolveModeAuth validates an AuthenticationMode of type iam or
// no-password-required, which stand alone and, for iam, need UserName == UserId.
func resolveModeAuth(cfg *cachedriver.UserConfig) (string, error) {
	if len(cfg.Passwords) > 0 || cfg.NoPasswordNeeded {
		return "", invalidCombination("%s authentication cannot be combined with passwords or NoPasswordRequired", cfg.AuthType)
	}

	if cfg.AuthType == authIAM && !strings.EqualFold(cfg.ID, cfg.Name) {
		return "", invalidCombination("IAM authentication requires UserName to equal UserId")
	}

	return cfg.AuthType, nil
}

// resolveAuth derives the auth type and password count of a create.
func resolveAuth(cfg *cachedriver.UserConfig) (authType string, count int, err error) {
	switch {
	case cfg.AuthType == authIAM || cfg.AuthType == authNoPasswordMode:
		t, err := resolveModeAuth(cfg)

		return t, 0, err
	case cfg.NoPasswordNeeded && len(cfg.Passwords) > 0:
		return "", 0, invalidCombination("NoPasswordRequired cannot be combined with Passwords")
	case cfg.NoPasswordNeeded:
		return authNoPassword, 0, nil
	case len(cfg.Passwords) > 0:
		return authPassword, len(cfg.Passwords), validatePasswords(cfg.Passwords)
	default:
		return "", 0, invalidCombination("one of Passwords, NoPasswordRequired or AuthenticationMode is required")
	}
}

// checkAuthType refuses an unknown AuthenticationMode.Type. "" means the request
// names none. The passwords themselves select the password mode.
func checkAuthType(authType string) error {
	switch authType {
	case "", authPassword, authIAM, authNoPasswordMode:
		return nil
	default:
		return invalidValue("Invalid value for AuthenticationMode.Type: %s", authType)
	}
}

// CreateUser creates an RBAC user.
func (m *Mock) CreateUser(_ context.Context, cfg *cachedriver.UserConfig) (*cachedriver.User, error) {
	if err := checkAuthType(cfg.AuthType); err != nil {
		return nil, err
	}

	engine, err := normalizeRBACEngine(cfg.Engine)
	if err != nil {
		return nil, err
	}

	if verr := validateRBACID("UserId", cfg.ID); verr != nil {
		return nil, verr
	}

	if cfg.Name == "" {
		return nil, invalidValue("UserName is required")
	}

	if verr := validateAccessString(cfg.AccessString); verr != nil {
		return nil, verr
	}

	authType, count, err := resolveAuth(cfg)
	if err != nil {
		return nil, err
	}

	id := strings.ToLower(cfg.ID)

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.users.Has(id) {
		return nil, newFault(cerrors.AlreadyExists, cachedriver.FaultUserAlreadyExists, "user %q already exists", id)
	}

	if m.users.Len() >= maxUsers {
		return nil, newFault(cerrors.ResourceExhausted, cachedriver.FaultUserQuotaExceeded, "the user quota (%d) is exceeded", maxUsers)
	}

	u := cachedriver.User{
		ID: id, Name: cfg.Name, Engine: engine, AccessString: cfg.AccessString, Status: statusActive,
		AuthType: authType, PasswordCount: count, MinimumEngineVersion: minRBACEngineVersion,
		ARN: m.rbacARN(m.opts.Region, "user", id),
	}

	m.users.Set(id, u)
	m.seedTags(u.ARN, cfg.Tags)
	m.recordEvent(sourceUser, id, "User created")

	return m.userView(&u), nil
}

// userView returns a copy of u with its group membership filled in. The caller
// holds mu.
func (m *Mock) userView(u *cachedriver.User) *cachedriver.User {
	out := *u
	if out.ARN == "" {
		out.ARN = m.rbacARN(m.opts.Region, "user", u.ID)
	}

	out.UserGroupIDs = nil

	groups := m.userGroups.SortedValues()
	for i := range groups {
		if slices.Contains(groups[i].UserIDs, u.ID) {
			out.UserGroupIDs = append(out.UserGroupIDs, groups[i].ID)
		}
	}

	return &out
}

// DescribeUsers lists users, optionally one by id and/or engine.
func (m *Mock) DescribeUsers(_ context.Context, id, engine string) ([]cachedriver.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if id != "" {
		u, ok := m.users.Get(strings.ToLower(id))
		if !ok {
			return nil, userNotFound(id)
		}

		return []cachedriver.User{*m.userView(&u)}, nil
	}

	all := m.users.SortedValues()
	out := make([]cachedriver.User, 0, len(all))

	for i := range all {
		if engine != "" && !strings.EqualFold(all[i].Engine, engine) {
			continue
		}

		out = append(out, *m.userView(&all[i]))
	}

	return out, nil
}

func userNotFound(id string) *cerrors.Error {
	return newFault(cerrors.NotFound, cachedriver.FaultUserNotFound, "user %q not found", id)
}

func userGroupNotFound(id string) *cerrors.Error {
	return newFault(cerrors.NotFound, cachedriver.FaultUserGroupNotFound, "user group %q not found", id)
}

// ModifyUser changes a user's access string or credentials.
func (m *Mock) ModifyUser(_ context.Context, ch *cachedriver.UserChange) (*cachedriver.User, error) {
	if err := checkAuthType(ch.AuthType); err != nil {
		return nil, err
	}

	if ch.AccessString != nil && ch.AppendAccessString != nil {
		return nil, invalidCombination("AccessString cannot be combined with AppendAccessString")
	}

	if ch.AccessString == nil && ch.AppendAccessString == nil && ch.NoPasswordNeeded == nil &&
		len(ch.Passwords) == 0 && ch.AuthType == "" {
		return nil, invalidCombination("no modification was requested")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	u, ok := m.users.Get(strings.ToLower(ch.ID))
	if !ok {
		return nil, userNotFound(ch.ID)
	}

	if err := applyUserChange(&u, ch); err != nil {
		return nil, err
	}

	m.users.Set(u.ID, u)
	m.recordEvent(sourceUser, u.ID, "User modified")

	return m.userView(&u), nil
}

func applyUserChange(u *cachedriver.User, ch *cachedriver.UserChange) error {
	if err := applyAccessChange(u, ch); err != nil {
		return err
	}

	return applyAuthChange(u, ch)
}

// authConflict reports more than one authentication method requested together.
func authConflict(noPass, passwords, iam bool) bool {
	n := 0

	for _, on := range []bool{noPass, passwords, iam} {
		if on {
			n++
		}
	}

	return n > 1
}

func applyAuthChange(u *cachedriver.User, ch *cachedriver.UserChange) error {
	noPass := ch.NoPasswordNeeded != nil && *ch.NoPasswordNeeded
	if authConflict(noPass, len(ch.Passwords) > 0, ch.AuthType != "") {
		return invalidCombination("conflicting authentication settings")
	}

	switch {
	case ch.AuthType == authIAM:
		if !strings.EqualFold(u.ID, u.Name) {
			return invalidCombination("IAM authentication requires UserName to equal UserId")
		}

		u.AuthType, u.PasswordCount = authIAM, 0
	case ch.AuthType == authNoPasswordMode:
		u.AuthType, u.PasswordCount = authNoPasswordMode, 0
	case noPass:
		u.AuthType, u.PasswordCount = authNoPassword, 0
	case len(ch.Passwords) > 0:
		if err := validatePasswords(ch.Passwords); err != nil {
			return err
		}

		u.AuthType, u.PasswordCount = authPassword, len(ch.Passwords)
	}

	return nil
}

func applyAccessChange(u *cachedriver.User, ch *cachedriver.UserChange) error {
	switch {
	case ch.AccessString != nil:
		if err := validateAccessString(*ch.AccessString); err != nil {
			return err
		}

		u.AccessString = *ch.AccessString
	case ch.AppendAccessString != nil:
		if err := validateAccessString(*ch.AppendAccessString); err != nil {
			return err
		}

		u.AccessString += " " + *ch.AppendAccessString
	}

	return nil
}

// DeleteUser removes a user from every group and deletes it.
func (m *Mock) DeleteUser(_ context.Context, id string) (*cachedriver.User, error) {
	id = strings.ToLower(id)

	m.mu.Lock()
	defer m.mu.Unlock()

	u, ok := m.users.Get(id)
	if !ok {
		return nil, userNotFound(id)
	}

	if id == defaultUserID {
		return nil, invalidValue("the default user cannot be deleted")
	}

	view := m.userView(&u)

	groups := m.userGroups.SortedValues()

	for i := range groups {
		if slices.Contains(groups[i].UserIDs, id) && u.Name == defaultUserName {
			return nil, newFault(cerrors.FailedPrecondition, cachedriver.FaultDefaultUserAssociated,
				"user %q is the default user of user group %q", id, groups[i].ID)
		}
	}

	for i := range groups {
		if slices.Contains(groups[i].UserIDs, id) {
			groups[i].UserIDs = slices.DeleteFunc(slices.Clone(groups[i].UserIDs), func(x string) bool { return x == id })
			m.userGroups.Set(groups[i].ID, groups[i])
		}
	}

	m.users.Delete(id)
	delete(m.tagsByARN, view.ARN)
	m.recordEvent(sourceUser, id, "User deleted")

	view.Status = statusDeleting

	return view, nil
}

// checkGroupUsers validates a group's membership: every user exists, with the
// group's engine, no duplicate names, and exactly one user named "default".
// The caller holds mu.
func (m *Mock) checkGroupUsers(engine string, ids []string) error {
	names := map[string]bool{}
	defaults := 0

	for _, id := range ids {
		u, ok := m.users.Get(id)
		if !ok {
			return userNotFound(id)
		}

		if u.ID != defaultUserID && u.Engine != engine {
			return invalidCombination("user %q uses engine %s, not %s", id, u.Engine, engine)
		}

		if names[u.Name] {
			return newFault(cerrors.InvalidArgument, cachedriver.FaultDuplicateUserName,
				"user group members must have unique names; %q repeats", u.Name)
		}

		names[u.Name] = true

		if u.Name == defaultUserName {
			defaults++
		}
	}

	if defaults == 0 {
		return newFault(cerrors.InvalidArgument, cachedriver.FaultDefaultUserRequired,
			"a user group requires a user named %q", defaultUserName)
	}

	return nil
}

func lowerAll(in []string) []string {
	out := make([]string, 0, len(in))

	for _, s := range in {
		out = append(out, strings.ToLower(s))
	}

	return out
}

// CreateUserGroup creates an RBAC user group.
func (m *Mock) CreateUserGroup(_ context.Context, cfg cachedriver.UserGroupConfig) (*cachedriver.UserGroup, error) {
	engine, err := normalizeRBACEngine(cfg.Engine)
	if err != nil {
		return nil, err
	}

	if verr := validateRBACID("UserGroupId", cfg.ID); verr != nil {
		return nil, verr
	}

	id := strings.ToLower(cfg.ID)
	ids := lowerAll(cfg.UserIDs)

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.userGroups.Has(id) {
		return nil, newFault(cerrors.AlreadyExists, cachedriver.FaultUserGroupAlreadyExists, "user group %q already exists", id)
	}

	if m.userGroups.Len() >= maxUserGroups {
		return nil, newFault(cerrors.ResourceExhausted, cachedriver.FaultUserGroupQuotaExceeded,
			"the user group quota (%d) is exceeded", maxUserGroups)
	}

	if cerr := m.checkGroupUsers(engine, ids); cerr != nil {
		return nil, cerr
	}

	g := cachedriver.UserGroup{
		ID: id, Engine: engine, Status: statusActive, UserIDs: ids, MinimumEngineVersion: minRBACEngineVersion,
		ARN: m.rbacARN(m.opts.Region, "usergroup", id),
	}
	m.userGroups.Set(id, g)
	m.seedTags(g.ARN, cfg.Tags)
	m.recordEvent(sourceUserGroup, id, "User group created")

	return m.groupView(&g), nil
}

// groupView returns a copy of g with its associations filled in. The caller
// holds mu.
func (m *Mock) groupView(g *cachedriver.UserGroup) *cachedriver.UserGroup {
	out := *g
	if out.ARN == "" {
		out.ARN = m.rbacARN(m.opts.Region, "usergroup", g.ID)
	}

	out.UserIDs = slices.Clone(g.UserIDs)
	out.ReplicationGroups, out.ServerlessCaches = nil, nil

	rgs := m.replicationGroups.SortedValues()
	for i := range rgs {
		if slices.Contains(rgs[i].UserGroupIDs, g.ID) {
			out.ReplicationGroups = append(out.ReplicationGroups, rgs[i].ID)
		}
	}

	scs := m.serverless.SortedValues()
	for i := range scs {
		if scs[i].UserGroupID == g.ID {
			out.ServerlessCaches = append(out.ServerlessCaches, scs[i].Name)
		}
	}

	return &out
}

// DescribeUserGroups lists user groups, or one by id.
func (m *Mock) DescribeUserGroups(_ context.Context, id string) ([]cachedriver.UserGroup, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return describeStored(m.userGroups, id, func(n string) error { return userGroupNotFound(n) },
		func(g *cachedriver.UserGroup) cachedriver.UserGroup { return *m.groupView(g) })
}

// ModifyUserGroup adds and removes members of a user group.
func (m *Mock) ModifyUserGroup(_ context.Context, ch cachedriver.UserGroupChange) (*cachedriver.UserGroup, error) {
	if len(ch.UserIDToAdd) == 0 && len(ch.UserIDToRem) == 0 {
		return nil, invalidCombination("UserIdsToAdd or UserIdsToRemove is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	g, ok := m.userGroups.Get(strings.ToLower(ch.ID))
	if !ok {
		return nil, userGroupNotFound(ch.ID)
	}

	ids := slices.Clone(g.UserIDs)

	for _, r := range lowerAll(ch.UserIDToRem) {
		if !slices.Contains(ids, r) {
			return nil, invalidValue("user %q is not a member of user group %q", r, g.ID)
		}

		ids = slices.DeleteFunc(ids, func(x string) bool { return x == r })
	}

	for _, a := range lowerAll(ch.UserIDToAdd) {
		if slices.Contains(ids, a) {
			return nil, invalidValue("user %q is already a member of user group %q", a, g.ID)
		}

		ids = append(ids, a)
	}

	if err := m.checkGroupUsers(g.Engine, ids); err != nil {
		return nil, err
	}

	g.UserIDs = ids
	m.userGroups.Set(g.ID, g)
	m.recordEvent(sourceUserGroup, g.ID, "User group modified")

	return m.groupView(&g), nil
}

// DeleteUserGroup deletes a user group that no replication group or serverless
// cache uses.
func (m *Mock) DeleteUserGroup(_ context.Context, id string) (*cachedriver.UserGroup, error) {
	id = strings.ToLower(id)

	m.mu.Lock()
	defer m.mu.Unlock()

	g, ok := m.userGroups.Get(id)
	if !ok {
		return nil, userGroupNotFound(id)
	}

	view := m.groupView(&g)
	if len(view.ReplicationGroups) > 0 || len(view.ServerlessCaches) > 0 {
		return nil, newFault(cerrors.FailedPrecondition, cachedriver.FaultInvalidUserGroupState,
			"user group %q is associated with a replication group or serverless cache", id)
	}

	m.userGroups.Delete(id)
	delete(m.tagsByARN, view.ARN)
	m.recordEvent(sourceUserGroup, id, "User group deleted")

	view.Status = statusDeleting

	return view, nil
}

// requireUserGroups validates user groups to attach to a replication group or
// serverless cache. The caller holds mu.
func (m *Mock) requireUserGroups(ids []string, engine string, transit bool) error {
	if len(ids) == 0 {
		return nil
	}

	if engine != engineRedis && engine != engineValkey {
		return invalidCombination("user groups apply only to Redis OSS and Valkey")
	}

	if !transit {
		return invalidCombination("in-transit encryption must be enabled to use user groups")
	}

	return m.requireGroupsOfEngine(ids, engine)
}

func (m *Mock) requireGroupsOfEngine(ids []string, engine string) error {
	for _, id := range ids {
		g, ok := m.userGroups.Get(id)
		if !ok {
			return userGroupNotFound(id)
		}

		if g.Engine != engine {
			return invalidCombination("user group %q uses engine %s, not %s", id, g.Engine, engine)
		}
	}

	return nil
}

// ModifyReplicationGroupUserGroups attaches and detaches user groups.
func (m *Mock) ModifyReplicationGroupUserGroups(
	_ context.Context, id string, add, remove []string,
) (*cachedriver.ReplicationGroup, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	rg, err := m.mutableReplicationGroup(id)
	if err != nil {
		return nil, err
	}

	rg = rg.Clone()
	add, remove = lowerAll(add), lowerAll(remove)

	if uerr := m.requireUserGroups(add, rg.Engine, rg.TransitEncryptionEnabled); uerr != nil {
		return nil, uerr
	}

	for _, r := range remove {
		if !slices.Contains(rg.UserGroupIDs, r) {
			return nil, invalidValue("user group %q is not associated with replication group %q", r, id)
		}

		rg.UserGroupIDs = slices.DeleteFunc(rg.UserGroupIDs, func(x string) bool { return x == r })
	}

	for _, a := range add {
		if !slices.Contains(rg.UserGroupIDs, a) {
			rg.UserGroupIDs = append(rg.UserGroupIDs, a)
		}
	}

	m.replicationGroups.Set(id, rg)

	out := rg.Clone()
	out.Status = m.settleRGStatus(id, out.Status)

	return &out, nil
}
