package insightscomponents

import (
	"crypto/rand"
	"encoding/hex"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

// maxAPIKeys is how many API keys one component can have.
const maxAPIKeys = 10

const apiKeyBytes = 20

// APIKey is one Application Insights API key. Key is the secret, returned only
// when the key is created.
type APIKey struct {
	ID                    string   `json:"id"`
	Name                  string   `json:"name"`
	Key                   string   `json:"key"`
	CreatedDate           string   `json:"createdDate"`
	LinkedReadProperties  []string `json:"linkedReadProperties,omitempty"`
	LinkedWriteProperties []string `json:"linkedWriteProperties,omitempty"`
}

// CreateAPIKey adds an API key to the component at sub/rg/name, assigning its
// id, secret and created date. Each linked property must be a path under the
// component's own resource id. The limit check and the write happen under the
// store lock, so concurrent creates cannot pass the limit.
func (m *Mock) CreateAPIKey(sub, rg, name, componentID string, apiKey *APIKey) (*APIKey, error) {
	if err := validateAPIKey(name, componentID, apiKey); err != nil {
		return nil, err
	}

	stored := *apiKey
	stored.ID = componentID + "/apikeys/" + idgen.UUID()
	stored.Key = newSecret()
	stored.CreatedDate = m.now()

	var err error

	found := m.store.Update(key(sub, rg, name), func(c *Component) *Component {
		if len(c.APIKeys) >= maxAPIKeys {
			err = cerrors.Newf(cerrors.InvalidArgument, "Component '%s' already has the maximum of %d API keys.", name, maxAPIKeys)

			return c
		}

		updated := *c
		updated.APIKeys = append(slices.Clone(c.APIKeys), stored)

		return &updated
	})

	if !found {
		return nil, cerrors.Newf(cerrors.NotFound,
			"The Resource 'Microsoft.Insights/components/%s' under resource group '%s' was not found.", name, rg)
	}

	if err != nil {
		return nil, err
	}

	return &stored, nil
}

func validateAPIKey(name, componentID string, key *APIKey) error {
	if strings.TrimSpace(key.Name) == "" {
		return cerrors.New(cerrors.InvalidArgument, "The API key name is required.")
	}

	if len(key.LinkedReadProperties)+len(key.LinkedWriteProperties) == 0 {
		return cerrors.New(cerrors.InvalidArgument, "The API key must grant at least one read or write permission.")
	}

	for _, p := range slices.Concat(key.LinkedReadProperties, key.LinkedWriteProperties) {
		if !strings.HasPrefix(strings.ToLower(p), strings.ToLower(componentID)+"/") {
			return cerrors.Newf(cerrors.InvalidArgument, "Linked property '%s' does not belong to component '%s'.", p, name)
		}
	}

	return nil
}

// APIKeyByID returns one API key of a component.
func (m *Mock) APIKeyByID(sub, rg, name, keyID string) (*APIKey, bool) {
	c, ok := m.Get(sub, rg, name)
	if !ok {
		return nil, false
	}

	i := slices.IndexFunc(c.APIKeys, func(k APIKey) bool { return strings.EqualFold(k.ID, keyID) })
	if i < 0 {
		return nil, false
	}

	k := c.APIKeys[i]

	return &k, true
}

// DeleteAPIKey removes an API key and returns it.
func (m *Mock) DeleteAPIKey(sub, rg, name, keyID string) (*APIKey, bool) {
	var removed *APIKey

	m.store.Update(key(sub, rg, name), func(c *Component) *Component {
		i := slices.IndexFunc(c.APIKeys, func(k APIKey) bool { return strings.EqualFold(k.ID, keyID) })
		if i < 0 {
			return c
		}

		k := c.APIKeys[i]
		removed = &k

		updated := *c
		updated.APIKeys = slices.Delete(slices.Clone(c.APIKeys), i, i+1)

		return &updated
	})

	return removed, removed != nil
}

func newSecret() string {
	b := make([]byte, apiKeyBytes)
	_, _ = rand.Read(b)

	return hex.EncodeToString(b)
}
