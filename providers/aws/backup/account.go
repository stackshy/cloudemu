package backup

import (
	"sync"

	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

// Account is the AWS Backup state one account shares across Regions: the global
// settings, and the Region mocks a cross-Region copy job writes to.
type Account struct {
	mu      sync.RWMutex
	regions map[string]*Mock
	global  *driver.GlobalSettings
}

// NewAccount returns an Account with no Regions and default global settings.
func NewAccount() *Account {
	return &Account{regions: map[string]*Mock{}}
}

// region returns the mock serving a Region, or nil when there is none.
func (a *Account) region(name string) *Mock {
	a.mu.RLock()
	defer a.mu.RUnlock()

	return a.regions[name]
}

// JoinAccount makes the mock share a's global settings and reach its Regions.
// The provider factory calls it once, before the mock serves requests.
func (m *Mock) JoinAccount(a *Account) {
	a.mu.Lock()
	defer a.mu.Unlock()

	a.regions[m.opts.Region] = m
	m.account = a
}

// Account returns the account state the mock shares with other Regions.
func (m *Mock) Account() *Account { return m.account }
