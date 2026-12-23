package backup

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// backupSnapshot is the full serialized state of the AWS Backup mock, each store
// under its own keys. Global is the account-wide settings, saved with every
// Region because they are shared. The wired services are not serialized.
type backupSnapshot struct {
	Vaults      map[string]driver.Vault                   `json:"vaults,omitempty"`
	Plans       map[string]driver.Plan                    `json:"plans,omitempty"`
	Selections  map[string]driver.Selection               `json:"selections,omitempty"`
	Points      map[string]pointRecord                    `json:"recoveryPoints,omitempty"`
	BackupJobs  map[string]backupJobRecord                `json:"backupJobs,omitempty"`
	CopyJobs    map[string]copyJobRecord                  `json:"copyJobs,omitempty"`
	RestoreJobs map[string]restoreJobRecord               `json:"restoreJobs,omitempty"`
	Holds       map[string]driver.LegalHold               `json:"legalHolds,omitempty"`
	Frameworks  map[string]driver.Framework               `json:"frameworks,omitempty"`
	ReportPlans map[string]driver.ReportPlan              `json:"reportPlans,omitempty"`
	TestPlans   map[string]driver.RestoreTestingPlan      `json:"restoreTestingPlans,omitempty"`
	TestSels    map[string]driver.RestoreTestingSelection `json:"restoreTestingSelections,omitempty"`
	Region      *driver.RegionSettings                    `json:"regionSettings,omitempty"`
	Global      *driver.GlobalSettings                    `json:"globalSettings,omitempty"`
}

// Snapshot captures the mock's entire state as JSON. includeAssets is unused:
// the data behind a recovery point belongs to the service it came from.
func (m *Mock) Snapshot(_ context.Context, _ bool) (json.RawMessage, error) {
	m.mu.RLock()
	snap := backupSnapshot{
		Vaults:      m.vaults.All(),
		Plans:       m.plans.All(),
		Selections:  m.selections.All(),
		Points:      m.points.All(),
		BackupJobs:  m.backupJobs.All(),
		CopyJobs:    m.copyJobs.All(),
		RestoreJobs: m.restoreJobs.All(),
		Holds:       m.holds.All(),
		Frameworks:  m.frameworks.All(),
		ReportPlans: m.reportPlans.All(),
		TestPlans:   m.testPlans.All(),
		TestSels:    m.testSels.All(),
	}

	if region := m.region; !reflect.DeepEqual(region, defaultRegionSettings()) {
		snap.Region = &region
	}
	m.mu.RUnlock()

	snap.Global = m.account.storedGlobalSettings()

	b, err := json.Marshal(snap)
	if err != nil {
		return nil, fmt.Errorf("backup: snapshot: %w", err)
	}

	return b, nil
}

// interrupted settles a job whose work was still under way when the snapshot was
// taken. Nothing would finish it after a restore.
func (t *timeline) interrupted() {
	if t.Outcome == "" {
		t.fail("The job was interrupted")
	}
}

func restoreStore[T any](s *memstore.Store[T], saved map[string]T) {
	for k := range saved {
		s.Set(k, saved[k])
	}
}

// Restore rebuilds the mock's state under the original identities, so a restore
// is transparent to clients.
func (m *Mock) Restore(_ context.Context, data json.RawMessage) error {
	var snap backupSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("backup: parse snapshot: %w", err)
	}

	m.mu.Lock()

	restoreStore(m.vaults, snap.Vaults)
	restoreStore(m.plans, snap.Plans)
	restoreStore(m.selections, snap.Selections)
	restoreStore(m.points, snap.Points)
	restoreStore(m.holds, snap.Holds)
	restoreStore(m.frameworks, snap.Frameworks)
	restoreStore(m.reportPlans, snap.ReportPlans)
	restoreStore(m.testPlans, snap.TestPlans)
	restoreStore(m.testSels, snap.TestSels)
	m.restoreJobRecords(&snap)

	if snap.Region != nil {
		m.region = *snap.Region
	}

	m.mu.Unlock()

	m.account.restoreGlobalSettings(snap.Global)

	return nil
}

func (m *Mock) restoreJobRecords(snap *backupSnapshot) {
	for id := range snap.BackupJobs {
		r := snap.BackupJobs[id]
		r.Timeline.interrupted()
		m.backupJobs.Set(id, r)
	}

	for id := range snap.CopyJobs {
		r := snap.CopyJobs[id]
		r.Timeline.interrupted()
		m.copyJobs.Set(id, r)
	}

	for id := range snap.RestoreJobs {
		r := snap.RestoreJobs[id]
		r.Timeline.interrupted()
		m.restoreJobs.Set(id, r)
	}
}
