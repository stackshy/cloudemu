package grafana

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"math/big"
	"slices"
	"time"

	"github.com/stackshy/cloudemu/v2/services/grafana/driver"
)

// tokenPrefix marks a Grafana service account token.
const tokenPrefix = "glsa_"

// Shape of the random part of an API key or token.
const (
	secretLen      = 32
	secretAlphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
)

// CreateWorkspaceServiceAccount creates a service account. Its name must be
// unique in the workspace.
func (m *Mock) CreateWorkspaceServiceAccount(
	_ context.Context, in *driver.CreateServiceAccountInput,
) (*driver.ServiceAccount, error) {
	if err := validateLength("name", in.Name, 1, maxAccountNameLen); err != nil {
		return nil, err
	}

	if err := validateRole("grafanaRole", in.Role); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	w, err := m.requireActive(in.WorkspaceID)
	if err != nil {
		return nil, err
	}

	if majorVersion(w.GrafanaVersion) < firstServiceAccountMajor {
		return nil, validation("workspaceId", "service accounts need Grafana version %d or later, workspace %s is on %s",
			firstServiceAccountMajor, w.ID, w.GrafanaVersion)
	}

	access := m.accessFor(in.WorkspaceID)

	for _, sa := range access.ServiceAccounts {
		if sa.Name == in.Name {
			return nil, alreadyExists(resServiceAccount, in.Name)
		}
	}

	if len(access.ServiceAccounts) >= maxPerWorkspace {
		return nil, quotaExceeded(in.WorkspaceID, resServiceAccount)
	}

	sa := driver.ServiceAccount{ID: access.nextID(), Name: in.Name, Role: in.Role}
	access.ServiceAccounts[sa.ID] = sa

	return &sa, nil
}

// DeleteWorkspaceServiceAccount deletes a service account and its tokens.
func (m *Mock) DeleteWorkspaceServiceAccount(_ context.Context, workspaceID, serviceAccountID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	access, err := m.writeServiceAccount(workspaceID, serviceAccountID)
	if err != nil {
		return err
	}

	delete(access.ServiceAccounts, serviceAccountID)

	for id := range access.Tokens {
		if access.Tokens[id].ServiceAccountID == serviceAccountID {
			delete(access.Tokens, id)
		}
	}

	return nil
}

// ListWorkspaceServiceAccounts returns a page of service accounts in creation
// order.
func (m *Mock) ListWorkspaceServiceAccounts(_ context.Context, workspaceID string, page driver.Page) (
	accounts []driver.ServiceAccount, nextToken string, err error,
) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	access, err := m.readAccess(workspaceID)
	if err != nil {
		return nil, "", err
	}

	accounts = make([]driver.ServiceAccount, 0, len(access.ServiceAccounts))
	for _, sa := range access.ServiceAccounts {
		accounts = append(accounts, sa)
	}

	slices.SortFunc(accounts, func(a, b driver.ServiceAccount) int { return compareIDs(a.ID, b.ID) })

	start, end, next := paginate(len(accounts), page)

	return accounts[start:end], next, nil
}

// CreateWorkspaceServiceAccountToken creates a token for a service account and
// returns its secret key, which is not kept. Token names are unique in the
// workspace, as they are in Grafana.
func (m *Mock) CreateWorkspaceServiceAccountToken(_ context.Context, in *driver.CreateServiceAccountTokenInput) (
	token *driver.ServiceAccountToken, key string, err error,
) {
	err = validateLength("name", in.Name, 1, maxAccountNameLen)
	if err != nil {
		return nil, "", err
	}

	err = validateSecondsToLive(in.SecondsToLive)
	if err != nil {
		return nil, "", err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	access, err := m.writeServiceAccount(in.WorkspaceID, in.ServiceAccountID)
	if err != nil {
		return nil, "", err
	}

	for id := range access.Tokens {
		if access.Tokens[id].Name == in.Name {
			return nil, "", alreadyExists(resServiceAccountToken, in.Name)
		}
	}

	if len(access.Tokens) >= maxPerWorkspace {
		return nil, "", quotaExceeded(in.WorkspaceID, resServiceAccountToken)
	}

	key, err = newTokenKey()
	if err != nil {
		return nil, "", err
	}

	now := m.now()
	created := driver.ServiceAccountToken{
		ID:               access.nextID(),
		ServiceAccountID: in.ServiceAccountID,
		Name:             in.Name,
		CreatedAt:        now,
		ExpiresAt:        now.Add(time.Duration(in.SecondsToLive) * time.Second),
	}
	access.Tokens[created.ID] = created

	return &created, key, nil
}

// DeleteWorkspaceServiceAccountToken deletes a token of a service account.
func (m *Mock) DeleteWorkspaceServiceAccountToken(_ context.Context, workspaceID, serviceAccountID, tokenID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	access, err := m.writeServiceAccount(workspaceID, serviceAccountID)
	if err != nil {
		return err
	}

	if t, ok := access.Tokens[tokenID]; !ok || t.ServiceAccountID != serviceAccountID {
		return resourceNotFound(resServiceAccountToken, tokenID)
	}

	delete(access.Tokens, tokenID)

	return nil
}

// ListWorkspaceServiceAccountTokens returns a page of a service account's
// tokens in creation order. Expired tokens stay listed until deleted.
func (m *Mock) ListWorkspaceServiceAccountTokens(
	_ context.Context, workspaceID, serviceAccountID string, page driver.Page,
) (tokens []driver.ServiceAccountToken, nextToken string, err error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	access, err := m.readAccess(workspaceID)
	if err != nil {
		return nil, "", err
	}

	if _, ok := access.ServiceAccounts[serviceAccountID]; !ok {
		return nil, "", resourceNotFound(resServiceAccount, serviceAccountID)
	}

	for id := range access.Tokens {
		if access.Tokens[id].ServiceAccountID == serviceAccountID {
			tokens = append(tokens, access.Tokens[id])
		}
	}

	slices.SortFunc(tokens, func(a, b driver.ServiceAccountToken) int { return compareIDs(a.ID, b.ID) })

	start, end, next := paginate(len(tokens), page)

	return tokens[start:end], next, nil
}

// writeServiceAccount returns the access state of an active workspace that has
// the given service account.
func (m *Mock) writeServiceAccount(workspaceID, serviceAccountID string) (*workspaceAccess, error) {
	if _, err := m.requireActive(workspaceID); err != nil {
		return nil, err
	}

	access := m.accessFor(workspaceID)
	if _, ok := access.ServiceAccounts[serviceAccountID]; !ok {
		return nil, resourceNotFound(resServiceAccount, serviceAccountID)
	}

	return access, nil
}

// compareIDs orders decimal ids numerically: a shorter one is smaller.
func compareIDs(a, b string) int {
	return cmp.Or(cmp.Compare(len(a), len(b)), cmp.Compare(a, b))
}

// newTokenKey mints a key in Grafana's token format: a prefix, a random secret
// and the CRC-32 of both, so tools that check the checksum accept it.
func newTokenKey() (string, error) {
	secret, err := randomSecret()
	if err != nil {
		return "", err
	}

	body := tokenPrefix + secret
	sum := binary.LittleEndian.AppendUint32(nil, crc32.ChecksumIEEE([]byte(body)))

	return body + "_" + hex.EncodeToString(sum), nil
}

func randomSecret() (string, error) {
	out := make([]byte, secretLen)
	size := big.NewInt(int64(len(secretAlphabet)))

	for i := range out {
		n, err := rand.Int(rand.Reader, size)
		if err != nil {
			return "", fmt.Errorf("grafana: generate secret: %w", err)
		}

		out[i] = secretAlphabet[n.Int64()]
	}

	return string(out), nil
}
