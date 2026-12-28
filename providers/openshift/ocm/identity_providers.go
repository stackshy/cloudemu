package ocm

import (
	"cmp"
	"context"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/services/ocm/driver"
)

// defaultMappingMethod is how OCM maps an identity to a user unless the caller
// says otherwise.
const defaultMappingMethod = "claim"

func idpKey(clusterID, id string) string { return clusterID + "/" + id }

func clusterNotFound(id string) error {
	return cerrors.Newf(cerrors.NotFound, "Cluster '%s' not found", id)
}

func idpNotFound(clusterID, id string) error {
	return cerrors.Newf(cerrors.NotFound, "Identity provider ID '%s' for cluster '%s' not found", id, clusterID)
}

// htpasswdUser checks the input of a new user and hashes the password.
func htpasswdUser(in driver.HTPasswdUserInput) (driver.HTPasswdUser, error) {
	if in.Username == "" || strings.ContainsAny(in.Username, "/:%") {
		return driver.HTPasswdUser{}, cerrors.Newf(cerrors.InvalidArgument,
			"invalid username '%s': it must not be empty or contain /, : or %%", in.Username)
	}

	hash, err := passwordHash(in)

	return driver.HTPasswdUser{ID: idgen.GenerateID(""), Username: in.Username, Hash: hash}, err
}

func passwordHash(in driver.HTPasswdUserInput) (string, error) {
	if in.HashedPassword != "" {
		return in.HashedPassword, nil
	}

	if in.Password == "" {
		return "", cerrors.New(cerrors.InvalidArgument, "a password is required")
	}

	return kubernetes.HashPassword(in.Password)
}

// newIdentityProvider checks the input and returns the provider to store.
func newIdentityProvider(clusterID string, in *driver.IdentityProviderInput) (*driver.IdentityProvider, error) {
	if in.Name == "" || in.Type == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "the name and the type of an identity provider are required")
	}

	if !slices.Contains(driver.IdentityProviderTypes(), in.Type) {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "Identity provider type '%s' is not supported", in.Type)
	}

	if in.MappingMethod != "" && !slices.Contains(driver.MappingMethods(), in.MappingMethod) {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "Mapping method '%s' is not supported", in.MappingMethod)
	}

	idp := driver.IdentityProvider{
		ID: idgen.GenerateID(""), ClusterID: clusterID, Name: in.Name, Type: in.Type,
		MappingMethod: cmp.Or(in.MappingMethod, defaultMappingMethod), Settings: in.Settings,
	}

	for _, u := range in.Users {
		user, err := htpasswdUser(u)
		if err != nil {
			return nil, err
		}

		if hasUser(idp.Users, user.Username) {
			return nil, userExists(user.Username)
		}

		idp.Users = append(idp.Users, user)
	}

	return &idp, nil
}

// CreateIdentityProvider adds an identity provider to a cluster. Users of an
// htpasswd provider can log in to the cluster at once; the emulator stores the
// other types but signs nobody in with them.
func (m *Mock) CreateIdentityProvider(
	_ context.Context, clusterID string, in *driver.IdentityProviderInput,
) (*driver.IdentityProvider, error) {
	idp, err := newIdentityProvider(clusterID, in)
	if err != nil {
		return nil, err
	}

	m.idpMu.Lock()
	defer m.idpMu.Unlock()

	if !m.clusters.Has(clusterID) {
		return nil, clusterNotFound(clusterID)
	}

	for _, other := range m.providersOf(clusterID) {
		if other.Name == in.Name {
			return nil, cerrors.Newf(cerrors.AlreadyExists, "Identity provider with name '%s' already exists in cluster '%s'", in.Name, clusterID)
		}
	}

	m.idps.Set(idpKey(clusterID, idp.ID), idp.Clone())
	m.push(idp)

	return idp, nil
}

// GetIdentityProvider returns one identity provider of a cluster.
func (m *Mock) GetIdentityProvider(_ context.Context, clusterID, id string) (*driver.IdentityProvider, error) {
	return m.provider(clusterID, id)
}

func (m *Mock) provider(clusterID, id string) (*driver.IdentityProvider, error) {
	idp, ok := m.idps.Get(idpKey(clusterID, id))
	if !ok {
		return nil, idpNotFound(clusterID, id)
	}

	idp = idp.Clone()

	return &idp, nil
}

// ListIdentityProviders returns the identity providers of a cluster.
func (m *Mock) ListIdentityProviders(_ context.Context, clusterID string) ([]driver.IdentityProvider, error) {
	if !m.clusters.Has(clusterID) {
		return nil, clusterNotFound(clusterID)
	}

	return m.providersOf(clusterID), nil
}

func (m *Mock) providersOf(clusterID string) []driver.IdentityProvider {
	var out []driver.IdentityProvider

	for _, idp := range m.idps.SortedValues() {
		if idp.ClusterID == clusterID {
			out = append(out, idp.Clone())
		}
	}

	return out
}

// DeleteIdentityProvider removes an identity provider: its users can no longer
// log in.
func (m *Mock) DeleteIdentityProvider(_ context.Context, clusterID, id string) error {
	m.idpMu.Lock()
	defer m.idpMu.Unlock()

	idp, err := m.provider(clusterID, id)
	if err != nil {
		return err
	}

	m.idps.Delete(idpKey(clusterID, id))

	if api, uid := m.dataPlane(clusterID); api != nil {
		api.DeleteIdentityProvider(uid, idp.Name)
	}

	return nil
}

func hasUser(users []driver.HTPasswdUser, name string) bool {
	return slices.ContainsFunc(users, func(u driver.HTPasswdUser) bool { return u.Username == name })
}

func userExists(name string) error {
	return cerrors.Newf(cerrors.AlreadyExists, "User with username '%s' already exists", name)
}

func userNotFound(id string) error {
	return cerrors.Newf(cerrors.NotFound, "HTPasswd user ID '%s' not found", id)
}

// editUsers changes the users of an htpasswd provider and gives the cluster the
// result.
func (m *Mock) editUsers(clusterID, id string, edit func(*driver.IdentityProvider) error) error {
	m.idpMu.Lock()
	defer m.idpMu.Unlock()

	idp, err := m.provider(clusterID, id)
	if err != nil {
		return err
	}

	if idp.Type != driver.TypeHTPasswd {
		return cerrors.Newf(cerrors.InvalidArgument, "Identity provider '%s' is not of type %s", id, driver.TypeHTPasswd)
	}

	if err := edit(idp); err != nil {
		return err
	}

	m.idps.Set(idpKey(clusterID, id), idp.Clone())
	m.push(idp)

	return nil
}

// push gives the cluster the users of an htpasswd provider. The caller holds
// m.idpMu, which keeps two changes in order.
func (m *Mock) push(idp *driver.IdentityProvider) {
	api, uid := m.dataPlane(idp.ClusterID)
	if api == nil || idp.Type != driver.TypeHTPasswd {
		return
	}

	hashes := make(map[string]string, len(idp.Users))
	for _, u := range idp.Users {
		hashes[u.Username] = u.Hash
	}

	api.PutHTPasswdProvider(uid, idp.Name, idp.MappingMethod, hashes)
}

// dataPlane returns the Kubernetes server of a cluster and its UID there, or nil
// without a data plane.
func (m *Mock) dataPlane(clusterID string) (api *kubernetes.APIServer, uid string) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if uid, ok := m.k8sUIDs[clusterID]; ok {
		return m.k8sAPI, uid
	}

	return nil, ""
}

// CreateHTPasswdUser adds a user to an htpasswd provider.
func (m *Mock) CreateHTPasswdUser(
	_ context.Context, clusterID, providerID string, in driver.HTPasswdUserInput,
) (*driver.HTPasswdUser, error) {
	user, err := htpasswdUser(in)
	if err != nil {
		return nil, err
	}

	err = m.editUsers(clusterID, providerID, func(idp *driver.IdentityProvider) error {
		if hasUser(idp.Users, user.Username) {
			return userExists(user.Username)
		}

		idp.Users = append(idp.Users, user)

		return nil
	})
	if err != nil {
		return nil, err
	}

	return &user, nil
}

// GetHTPasswdUser returns one user of an htpasswd provider.
func (m *Mock) GetHTPasswdUser(_ context.Context, clusterID, providerID, userID string) (*driver.HTPasswdUser, error) {
	idp, err := m.provider(clusterID, providerID)
	if err != nil {
		return nil, err
	}

	i := userIndex(idp, userID)
	if i < 0 {
		return nil, userNotFound(userID)
	}

	return &idp.Users[i], nil
}

func userIndex(idp *driver.IdentityProvider, id string) int {
	return slices.IndexFunc(idp.Users, func(u driver.HTPasswdUser) bool { return u.ID == id })
}

// ListHTPasswdUsers returns the users of an htpasswd provider.
func (m *Mock) ListHTPasswdUsers(_ context.Context, clusterID, providerID string) ([]driver.HTPasswdUser, error) {
	idp, err := m.provider(clusterID, providerID)
	if err != nil {
		return nil, err
	}

	return idp.Users, nil
}

// UpdateHTPasswdUser changes the password of a user. The name stays.
func (m *Mock) UpdateHTPasswdUser(
	_ context.Context, clusterID, providerID, userID string, in driver.HTPasswdUserInput,
) (*driver.HTPasswdUser, error) {
	hash, err := passwordHash(in)
	if err != nil {
		return nil, err
	}

	var out driver.HTPasswdUser

	err = m.editUsers(clusterID, providerID, func(idp *driver.IdentityProvider) error {
		i := userIndex(idp, userID)
		if i < 0 {
			return userNotFound(userID)
		}

		idp.Users[i].Hash = hash
		out = idp.Users[i]

		return nil
	})
	if err != nil {
		return nil, err
	}

	return &out, nil
}

// DeleteHTPasswdUser removes a user from an htpasswd provider.
func (m *Mock) DeleteHTPasswdUser(_ context.Context, clusterID, providerID, userID string) error {
	return m.editUsers(clusterID, providerID, func(idp *driver.IdentityProvider) error {
		i := userIndex(idp, userID)
		if i < 0 {
			return userNotFound(userID)
		}

		idp.Users = slices.Delete(idp.Users, i, i+1)

		return nil
	})
}
