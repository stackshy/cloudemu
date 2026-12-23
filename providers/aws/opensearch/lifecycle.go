package opensearch

import (
	"time"

	"github.com/stackshy/cloudemu/v2/internal/settle"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

// Settle windows of a domain under config.Options.AsyncSettle. Real domains
// take many minutes; the emulator keeps the transitions short so a polling
// client sees them. With AsyncSettle off every transition is immediate.
const (
	domainCreateSettle = settle.DefaultClusterSettle // Creating -> Active
	domainDeleteSettle = settle.DefaultClusterSettle // Deleting -> removed
)

// settleUntil returns when a window of the given default length opened now
// closes, or the zero time when AsyncSettle is off.
func (m *Mock) settleUntil(d time.Duration) time.Time {
	dur := m.opts.SettleDuration(d)
	if dur <= 0 {
		return time.Time{}
	}

	return m.now().Add(dur)
}

// domainStateAt returns the domain's DomainProcessingStatus at t. The caller
// holds dd.mu.
func domainStateAt(dd *domainData, t time.Time) string {
	if !dd.status.Deleted && t.Before(dd.readyAt) {
		return driver.ProcessingCreating
	}

	return dd.status.DomainProcessingStatus
}

// changeableLocked rejects a change to a domain that is being deleted. The
// caller holds dd.mu.
func changeableLocked(dd *domainData) error {
	if dd.status.Deleted {
		return validation("Domain is still being deleted: %s", dd.status.DomainName)
	}

	return nil
}

// observedStatus returns a deep copy of the domain's status as a client sees
// it at t: a domain has no endpoint until its Creating window ends. The caller
// holds dd.mu.
func observedStatus(dd *domainData, t time.Time) driver.DomainStatus {
	out := snapshotStatus(dd.status)

	if t.Before(dd.readyAt) {
		out.Processing = true
		out.DomainProcessingStatus = domainStateAt(dd, t)
		out.Endpoint, out.Endpoints = "", nil
	}

	return out
}

// goneAt reports whether a deleted domain's window has ended at t.
func goneAt(dd *domainData, t time.Time) bool {
	dd.mu.RLock()
	defer dd.mu.RUnlock()

	return dd.status.Deleted && !t.Before(dd.deleteAt)
}

// lookup returns a stored domain, first removing it when its Deleting window
// has ended.
func (m *Mock) lookup(name string) (*domainData, bool) {
	dd, ok := m.domains.Get(name)
	if !ok || m.reapIfGone(name, dd, m.now()) {
		return nil, false
	}

	return dd, true
}

// claimDomain stores a new domain under its name and reports false when the
// name is taken. A domain that has finished deleting frees it.
func (m *Mock) claimDomain(name string, dd *domainData) bool {
	if old, ok := m.domains.Get(name); ok {
		m.reapIfGone(name, old, m.now())
	}

	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()

	return m.domains.SetIfAbsent(name, dd)
}

// reapIfGone removes a domain whose Deleting window has ended at t, with the
// package associations, VPC endpoints and connections that refer to it. It
// reports whether the domain is gone. Callers must not hold dd.mu.
func (m *Mock) reapIfGone(name string, dd *domainData, t time.Time) bool {
	if !goneAt(dd, t) {
		return false
	}

	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()

	// Another caller may have removed it, and a new domain may hold the name.
	if cur, ok := m.domains.Get(name); ok && cur == dd {
		m.releaseDomainAssociations(name)
		m.cascadeDeleteDomainRefs(name)
		m.domains.Delete(name)
	}

	return true
}
