package grafana

import (
	"strconv"
	"time"

	"github.com/stackshy/cloudemu/v2/services/grafana/driver"
)

// maxPerWorkspace is the fixed quota on each of API keys, service accounts and
// service account tokens in a workspace. Expired tokens count until deleted.
const maxPerWorkspace = 100

// apiKey records an API key. The secret itself is handed to the caller at
// create and never kept.
type apiKey struct {
	Role    string    `json:"role"`
	Expires time.Time `json:"expires"`
}

// workspaceAccess is everything that grants access to one workspace. It is
// removed with the workspace.
type workspaceAccess struct {
	// LastID is the last id given to a service account or token.
	LastID          int                                   `json:"lastId,omitempty"`
	APIKeys         map[string]apiKey                     `json:"apiKeys,omitempty"`         // by key name
	ServiceAccounts map[string]driver.ServiceAccount      `json:"serviceAccounts,omitempty"` // by id
	Tokens          map[string]driver.ServiceAccountToken `json:"tokens,omitempty"`          // by id
	Permissions     map[string]driver.PermissionEntry     `json:"permissions,omitempty"`     // by permissionKey
}

// init makes every map writable. Maps that were empty in a snapshot come back
// nil.
func (a *workspaceAccess) init() *workspaceAccess {
	if a.APIKeys == nil {
		a.APIKeys = map[string]apiKey{}
	}

	if a.ServiceAccounts == nil {
		a.ServiceAccounts = map[string]driver.ServiceAccount{}
	}

	if a.Tokens == nil {
		a.Tokens = map[string]driver.ServiceAccountToken{}
	}

	if a.Permissions == nil {
		a.Permissions = map[string]driver.PermissionEntry{}
	}

	return a
}

func (a *workspaceAccess) nextID() string {
	a.LastID++

	return strconv.Itoa(a.LastID)
}

// accessFor returns the access state of an existing workspace. A workspace with
// none yet gets an empty state, which only a writer may ask for.
func (m *Mock) accessFor(workspaceID string) *workspaceAccess {
	a, ok := m.access[workspaceID]
	if !ok {
		a = (&workspaceAccess{}).init()
		m.access[workspaceID] = a
	}

	return a
}

// readAccess returns the access state of a workspace for reading, or a
// ResourceNotFoundException when the workspace does not exist.
func (m *Mock) readAccess(workspaceID string) (*workspaceAccess, error) {
	if _, ok := m.lookup(workspaceID); !ok {
		return nil, notFound(workspaceID)
	}

	if a, ok := m.access[workspaceID]; ok {
		return a, nil
	}

	return &workspaceAccess{}, nil
}
