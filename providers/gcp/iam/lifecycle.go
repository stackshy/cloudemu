package iam

import (
	"context"
	"crypto/sha256"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// GCP keeps deleted service accounts and custom roles recoverable for a while.
// https://cloud.google.com/iam/docs/service-accounts-delete-undelete and
// https://cloud.google.com/iam/docs/creating-custom-roles
const (
	accountUndeleteWindow = 30 * 24 * time.Hour
	roleUndeleteWindow    = 7 * 24 * time.Hour
	// roleIDReservation is how long a deleted role id cannot be used again.
	roleIDReservation = 44 * 24 * time.Hour

	// uniqueIDDigits is the length of a real service account uniqueId.
	uniqueIDDigits = 21
	decimalBase    = 10

	keyStatusInactive = "Inactive"

	// maxUserKeys is the number of user-managed keys one account may hold.
	// https://cloud.google.com/iam/docs/keys-create-delete
	maxUserKeys = 10
	// systemKeyMarker is the PEM header line of a Google-managed key, which does
	// not count against maxUserKeys.
	systemKeyMarker = "Key-Type: SYSTEM_MANAGED"

	// maxCustomRoles is the number of custom roles one project or organization
	// may hold. https://cloud.google.com/iam/quotas
	maxCustomRoles = 300
)

// deletedUser is a soft-deleted service account with everything undelete
// brings back.
type deletedUser struct {
	User      *userData
	Keys      []*accessKeyData
	Policies  map[string]bool
	DeletedAt time.Time
}

// deletedRole is a soft-deleted custom role.
type deletedRole struct {
	Role      *roleData
	Policies  map[string]bool
	DeletedAt time.Time
}

// uniqueID derives the 21-digit unique id of the generation-th account created
// under email. A recreated account gets a different id, as in real IAM.
func uniqueID(email string, generation int) string {
	seed := "uid:" + email
	if generation > 0 {
		seed += "#" + strconv.Itoa(generation)
	}

	sum := sha256.Sum256([]byte(seed))
	ten := big.NewInt(decimalBase)
	lo := new(big.Int).Exp(ten, big.NewInt(uniqueIDDigits-1), nil)
	span := new(big.Int).Sub(new(big.Int).Exp(ten, big.NewInt(uniqueIDDigits), nil), lo)

	n := new(big.Int).SetBytes(sum[:])

	return n.Add(n.Mod(n, span), lo).String()
}

// generation counts the deleted accounts that used email. Caller holds m.life.
func (m *Mock) generation(email string) int {
	n, _ := m.generations.Get(email)
	return n
}

// softDeleteUser moves an account, its keys and its attached policies to the
// tombstones.
func (m *Mock) softDeleteUser(name string) error {
	m.life.Lock()
	defer m.life.Unlock()

	u, ok := m.users.Get(name)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "service account %q not found", name)
	}

	tomb := &deletedUser{User: u, DeletedAt: m.opts.Clock.Now()}

	for id, ak := range m.accessKeys.All() {
		if ak.UserName == name {
			tomb.Keys = append(tomb.Keys, ak)

			m.accessKeys.Delete(id)
		}
	}

	m.mu.Lock()
	tomb.Policies = m.userPolicies[name]
	delete(m.userPolicies, name)
	m.mu.Unlock()

	m.users.Delete(name)
	m.generations.Set(name, m.generation(name)+1)
	m.pruneTombstones()
	m.deletedUsers.Set(u.ID, tomb)

	return nil
}

// pruneTombstones drops tombstones past their window. Caller holds m.life.
func (m *Mock) pruneTombstones() {
	now := m.opts.Clock.Now()

	for id, t := range m.deletedUsers.All() {
		if now.Sub(t.DeletedAt) >= accountUndeleteWindow {
			m.deletedUsers.Delete(id)
		}
	}

	for key, t := range m.deletedRoles.All() {
		if now.Sub(t.DeletedAt) >= roleIDReservation {
			m.deletedRoles.Delete(key)
		}
	}
}

// findDeletedUser returns the tombstone named by a uniqueId, or the latest one
// of an email. Caller holds m.life.
func (m *Mock) findDeletedUser(nameOrID string) (string, *deletedUser) {
	if t, ok := m.deletedUsers.Get(nameOrID); ok {
		return nameOrID, t
	}

	var (
		id    string
		found *deletedUser
	)

	for k, t := range m.deletedUsers.All() {
		if t.User.Name == nameOrID && (found == nil || t.DeletedAt.After(found.DeletedAt)) {
			id, found = k, t
		}
	}

	return id, found
}

// UndeleteUser restores a service account deleted in the last 30 days, named by
// uniqueId or email, with its keys and disabled state.
func (m *Mock) UndeleteUser(_ context.Context, nameOrID string) (*driver.UserInfo, error) {
	m.life.Lock()
	defer m.life.Unlock()

	m.pruneTombstones()

	id, tomb := m.findDeletedUser(nameOrID)
	if tomb == nil {
		return nil, cerrors.Newf(cerrors.NotFound, "service account %q was not found or is not recoverable", nameOrID)
	}

	name := tomb.User.Name
	if !m.users.SetIfAbsent(name, tomb.User) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "service account %q already exists", name)
	}

	for _, ak := range tomb.Keys {
		m.accessKeys.Set(ak.AccessKeyID, ak)
	}

	m.mu.Lock()
	if len(tomb.Policies) > 0 {
		m.userPolicies[name] = tomb.Policies
	}
	m.mu.Unlock()

	m.deletedUsers.Delete(id)

	info := toUserInfo(tomb.User)

	return &info, nil
}

// editUser replaces a stored account with a modified copy.
func (m *Mock) editUser(name string, edit func(*userData)) (*driver.UserInfo, error) {
	m.life.Lock()
	defer m.life.Unlock()

	u, ok := m.users.Get(name)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "service account %q not found", name)
	}

	next := *u
	next.Tags = copyTags(u.Tags)
	edit(&next)
	m.users.Set(name, &next)

	info := toUserInfo(&next)

	return &info, nil
}

// UpdateUser merges tags into a service account in place, so its keys, attached
// policies, unique id and creation time survive.
func (m *Mock) UpdateUser(_ context.Context, name string, tags map[string]string) (*driver.UserInfo, error) {
	return m.editUser(name, func(u *userData) {
		for k, v := range tags {
			u.Tags[k] = v
		}
	})
}

// SetUserDisabled disables or enables a service account.
func (m *Mock) SetUserDisabled(_ context.Context, name string, disabled bool) error {
	_, err := m.editUser(name, func(u *userData) { u.Disabled = disabled })
	return err
}

// UserDisabled reports whether the service account is disabled.
func (m *Mock) UserDisabled(name string) bool {
	u, ok := m.users.Get(name)
	return ok && u.Disabled
}

// UserByUniqueID returns the email of the live account with that uniqueId.
func (m *Mock) UserByUniqueID(id string) (string, bool) {
	for name, u := range m.users.All() {
		if u.ID == id {
			return name, true
		}
	}

	return "", false
}

// SetAccessKeyDisabled disables or enables a service account key.
func (m *Mock) SetAccessKeyDisabled(_ context.Context, userName, accessKeyID string, disabled bool) error {
	m.life.Lock()
	defer m.life.Unlock()

	ak, ok := m.accessKeys.Get(accessKeyID)
	if !ok || ak.UserName != userName {
		return cerrors.Newf(cerrors.NotFound, "service account key %q not found", accessKeyID)
	}

	next := *ak
	next.Status = keyStatusActive

	if disabled {
		next.Status = keyStatusInactive
	}

	m.accessKeys.Set(accessKeyID, &next)

	return nil
}

// AccessKeyDisabled reports whether the key is disabled.
func (m *Mock) AccessKeyDisabled(accessKeyID string) bool {
	ak, ok := m.accessKeys.Get(accessKeyID)
	return ok && ak.Status == keyStatusInactive
}

// checkKeyQuota rejects an 11th user-managed key. Caller holds m.life.
func (m *Mock) checkKeyQuota(userName string) error {
	n := 0

	for _, ak := range m.accessKeys.All() {
		if ak.UserName == userName && !strings.Contains(ak.SecretAccessKey, systemKeyMarker) {
			n++
		}
	}

	if n >= maxUserKeys {
		return cerrors.New(cerrors.FailedPrecondition, "Precondition check failed.")
	}

	return nil
}

// checkRoleQuota rejects a custom role past the limit of the request scope. A
// deleted role counts until its undelete window ends. Caller holds m.life.
// https://cloud.google.com/iam/docs/creating-custom-roles
func (m *Mock) checkRoleQuota(ctx context.Context) error {
	scope := projectctx.ProjectOr(ctx, m.opts.ProjectID)
	now := m.opts.Clock.Now()
	n := 0

	for _, key := range m.roles.Keys() {
		if p, _, _ := projectctx.Split(key); p == scope {
			n++
		}
	}

	for key, t := range m.deletedRoles.All() {
		if p, _, _ := projectctx.Split(key); p == scope && now.Sub(t.DeletedAt) < roleUndeleteWindow {
			n++
		}
	}

	if n >= maxCustomRoles {
		return cerrors.Newf(cerrors.ResourceExhausted, "Maximum number of roles reached. Maximum is: %d", maxCustomRoles)
	}

	return nil
}

// softDeleteRole moves a custom role to the tombstones.
func (m *Mock) softDeleteRole(ctx context.Context, name string) error {
	m.life.Lock()
	defer m.life.Unlock()

	key := m.roleKey(ctx, name)

	r, ok := m.roles.Get(key)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "role %q not found", name)
	}

	m.mu.Lock()
	tomb := &deletedRole{Role: r, Policies: m.rolePolicies[key], DeletedAt: m.opts.Clock.Now()}
	delete(m.rolePolicies, key)
	m.mu.Unlock()

	m.roles.Delete(key)
	m.pruneTombstones()
	m.deletedRoles.Set(key, tomb)

	return nil
}

// DeletedRole returns a soft-deleted custom role whose id is still reserved.
func (m *Mock) DeletedRole(ctx context.Context, name string) (*driver.RoleInfo, bool) {
	m.life.Lock()
	defer m.life.Unlock()

	m.pruneTombstones()

	t, ok := m.deletedRoles.Get(m.roleKey(ctx, name))
	if !ok {
		return nil, false
	}

	info := toRoleInfo(t.Role)

	return &info, true
}

// DeletedRoles returns the soft-deleted custom roles of the request project.
func (m *Mock) DeletedRoles(ctx context.Context) []driver.RoleInfo {
	m.life.Lock()
	defer m.life.Unlock()

	m.pruneTombstones()

	project := projectctx.ProjectOr(ctx, m.opts.ProjectID)

	var out []driver.RoleInfo

	for key, t := range m.deletedRoles.All() {
		if p, _, _ := projectctx.Split(key); p == project {
			out = append(out, toRoleInfo(t.Role))
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out
}

// UndeleteRole restores a custom role deleted in the last 7 days.
func (m *Mock) UndeleteRole(ctx context.Context, name string) (*driver.RoleInfo, error) {
	m.life.Lock()
	defer m.life.Unlock()

	m.pruneTombstones()

	key := m.roleKey(ctx, name)

	t, ok := m.deletedRoles.Get(key)
	if !ok {
		if m.roles.Has(key) {
			return nil, cerrors.Newf(cerrors.FailedPrecondition, "role %q is not deleted", name)
		}

		return nil, cerrors.Newf(cerrors.NotFound, "role %q not found", name)
	}

	if m.opts.Clock.Now().Sub(t.DeletedAt) >= roleUndeleteWindow {
		return nil, cerrors.Newf(cerrors.FailedPrecondition, "role %q can no longer be undeleted", name)
	}

	m.roles.Set(key, t.Role)

	m.mu.Lock()
	if len(t.Policies) > 0 {
		m.rolePolicies[key] = t.Policies
	}
	m.mu.Unlock()

	m.deletedRoles.Delete(key)

	info := toRoleInfo(t.Role)

	return &info, nil
}

// UpdateRole replaces the stored definition of a live custom role.
func (m *Mock) UpdateRole(ctx context.Context, name, doc string) (*driver.RoleInfo, error) {
	m.life.Lock()
	defer m.life.Unlock()

	key := m.roleKey(ctx, name)

	r, ok := m.roles.Get(key)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "role %q not found", name)
	}

	next := *r
	next.AssumeRolePolicyDoc = doc
	m.roles.Set(key, &next)

	info := toRoleInfo(&next)

	return &info, nil
}
