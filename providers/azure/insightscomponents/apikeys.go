package insightscomponents

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/insightscomponents/driver"
)

// maxAPIKeys is how many API keys one component can have.
const maxAPIKeys = 10

const apiKeyBytes = 20

// CreateAPIKey adds an API key to a component, assigning its id, secret and
// created date. The limit check and the write happen under the store lock, so
// concurrent creates cannot pass the limit.
func (m *Mock) CreateAPIKey(_ context.Context, ref driver.ComponentRef, in *driver.APIKeyInput) (*driver.APIKey, error) {
	var created driver.APIKey

	_, err := m.mutate(ref, func(c *driver.Component) error {
		if err := validateAPIKey(ref, in); err != nil {
			return err
		}

		if len(c.APIKeys) >= maxAPIKeys {
			return cerrors.Newf(cerrors.InvalidArgument, "Component '%s' already has the maximum of %d API keys.", ref.Name, maxAPIKeys)
		}

		created = driver.APIKey{
			ID:                    apiKeyID(ref, idgen.UUID()),
			Name:                  in.Name,
			Key:                   newSecret(),
			CreatedDate:           m.now(),
			LinkedReadProperties:  slices.Clone(in.LinkedReadProperties),
			LinkedWriteProperties: slices.Clone(in.LinkedWriteProperties),
		}
		c.APIKeys = append(c.APIKeys, created)

		return nil
	})
	if err != nil {
		return nil, err
	}

	out := created.Clone()

	return &out, nil
}

func validateAPIKey(ref driver.ComponentRef, in *driver.APIKeyInput) error {
	if strings.TrimSpace(in.Name) == "" {
		return cerrors.New(cerrors.InvalidArgument, "The API key name is required.")
	}

	if len(in.LinkedReadProperties)+len(in.LinkedWriteProperties) == 0 {
		return cerrors.New(cerrors.InvalidArgument, "The API key must grant at least one read or write permission.")
	}

	owner := strings.ToLower(componentID(ref)) + "/"

	for _, p := range slices.Concat(in.LinkedReadProperties, in.LinkedWriteProperties) {
		if !strings.HasPrefix(strings.ToLower(p), owner) {
			return cerrors.Newf(cerrors.InvalidArgument, "Linked property '%s' does not belong to component '%s'.", p, ref.Name)
		}
	}

	return nil
}

func apiKeyID(ref driver.ComponentRef, keyID string) string {
	return componentID(ref) + "/apikeys/" + keyID
}

func keyIndex(c *driver.Component, ref driver.ComponentRef, keyID string) (int, error) {
	id := apiKeyID(ref, keyID)

	i := slices.IndexFunc(c.APIKeys, func(k driver.APIKey) bool { return strings.EqualFold(k.ID, id) })
	if i < 0 {
		return 0, cerrors.NewReasonf(cerrors.NotFound, driver.ReasonAPIKeyNotFound, "The API key '%s' was not found.", keyID)
	}

	return i, nil
}

// ListAPIKeys returns a component's API keys in creation order.
func (m *Mock) ListAPIKeys(ctx context.Context, ref driver.ComponentRef) ([]driver.APIKey, error) {
	c, err := m.GetComponent(ctx, ref)
	if err != nil {
		return nil, err
	}

	return c.APIKeys, nil
}

// GetAPIKey returns one API key of a component.
func (m *Mock) GetAPIKey(ctx context.Context, ref driver.ComponentRef, keyID string) (*driver.APIKey, error) {
	c, err := m.GetComponent(ctx, ref)
	if err != nil {
		return nil, err
	}

	i, err := keyIndex(c, ref, keyID)
	if err != nil {
		return nil, err
	}

	return &c.APIKeys[i], nil
}

// DeleteAPIKey removes an API key and returns it.
func (m *Mock) DeleteAPIKey(ctx context.Context, ref driver.ComponentRef, keyID string) (_ *driver.APIKey, err error) {
	defer m.Extensions().Deleted(ctx, &err, ref.Subscription, ref.ResourceGroup, "Microsoft.Insights/components/ApiKeys", ref.Name, keyID)

	var removed driver.APIKey

	_, err = m.mutate(ref, func(c *driver.Component) error {
		i, missing := keyIndex(c, ref, keyID)
		if missing != nil {
			return missing
		}

		removed = c.APIKeys[i]
		c.APIKeys = slices.Delete(c.APIKeys, i, i+1)

		return nil
	})
	if err != nil {
		return nil, err
	}

	return &removed, nil
}

func newSecret() string {
	b := make([]byte, apiKeyBytes)
	_, _ = rand.Read(b)

	return hex.EncodeToString(b)
}
