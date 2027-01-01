package backup

import (
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

// Account links the Region mocks of one account: a cross-Region copy job writes
// to another one, and a change of the global settings reaches all of them.
type Account interface {
	// region returns the mock serving a Region, or nil when there is none.
	region(name string) *Mock
	join(m *Mock)
	updateGlobalSettings(from *Mock, settings map[string]string, at time.Time)
	setGlobalSettings(g *driver.GlobalSettings)
}

// accountRegions is the Account the emulator uses. It keeps no state of its own:
// every Region saves its copy of the settings.
type accountRegions struct {
	mu      sync.RWMutex
	regions map[string]*Mock
}

// NewAccount returns an Account with no Regions.
func NewAccount() Account {
	return &accountRegions{regions: map[string]*Mock{}}
}

func (a *accountRegions) region(name string) *Mock {
	a.mu.RLock()
	defer a.mu.RUnlock()

	return a.regions[name]
}

func (a *accountRegions) join(m *Mock) {
	a.mu.Lock()
	defer a.mu.Unlock()

	// Every Region holds the same settings, so any one has the current ones.
	for _, r := range a.regions {
		if stored := r.global.Load(); stored.Settings != nil {
			m.storeGlobalSettings(&stored)
		}

		break
	}

	a.regions[m.opts.Region] = m
}

// JoinAccount makes the mock share a's global settings and reach its Regions.
// The provider factory calls it once, before the mock serves requests.
func (m *Mock) JoinAccount(a Account) {
	a.join(m)
	m.account = a
}

// Account returns the account the mock shares with other Regions.
func (m *Mock) Account() Account { return m.account }
