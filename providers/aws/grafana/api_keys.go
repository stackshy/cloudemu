package grafana

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"

	"github.com/stackshy/cloudemu/v2/services/grafana/driver"
)

// CreateWorkspaceAPIKey creates an API key and returns its secret, which is not
// kept. API keys do not exist in Grafana 12 and later.
func (m *Mock) CreateWorkspaceAPIKey(_ context.Context, in *driver.CreateAPIKeyInput) (string, error) {
	if err := validateLength("keyName", in.Name, 1, maxAPIKeyNameLen); err != nil {
		return "", err
	}

	if err := validateRole("keyRole", in.Role); err != nil {
		return "", err
	}

	if err := validateSecondsToLive(in.SecondsToLive); err != nil {
		return "", err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	w, err := m.requireActive(in.WorkspaceID)
	if err != nil {
		return "", err
	}

	if majorVersion(w.GrafanaVersion) >= firstNoAPIKeyMajor {
		return "", validation("workspaceId",
			"API keys are not supported in Grafana version %s, use a service account token", w.GrafanaVersion)
	}

	access := m.accessFor(in.WorkspaceID)

	if _, ok := access.APIKeys[in.Name]; ok {
		return "", alreadyExists(resAPIKey, in.Name)
	}

	if len(access.APIKeys) >= maxPerWorkspace {
		return "", quotaExceeded(in.WorkspaceID, resAPIKey)
	}

	secret, err := newAPIKeySecret(in.Name)
	if err != nil {
		return "", err
	}

	access.APIKeys[in.Name] = apiKey{
		Role:    in.Role,
		Expires: m.now().Add(time.Duration(in.SecondsToLive) * time.Second),
	}

	return secret, nil
}

// DeleteWorkspaceAPIKey deletes an API key by name.
func (m *Mock) DeleteWorkspaceAPIKey(_ context.Context, workspaceID, keyName string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, err := m.requireActive(workspaceID); err != nil {
		return err
	}

	access := m.accessFor(workspaceID)
	if _, ok := access.APIKeys[keyName]; !ok {
		return resourceNotFound(resAPIKey, keyName)
	}

	delete(access.APIKeys, keyName)

	return nil
}

// newAPIKeySecret mints a key in Grafana's own format: base64 of a JSON object
// holding the random key, its name and the organization id.
func newAPIKeySecret(name string) (string, error) {
	random, err := randomSecret()
	if err != nil {
		return "", err
	}

	b, err := json.Marshal(struct {
		Key   string `json:"k"`
		Name  string `json:"n"`
		OrgID int    `json:"id"`
	}{Key: random, Name: name, OrgID: 1})
	if err != nil {
		return "", fmt.Errorf("grafana: encode api key: %w", err)
	}

	return base64.StdEncoding.EncodeToString(b), nil
}
