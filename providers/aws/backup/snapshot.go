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

var _ snapshot.Versioned = (*Mock)(nil)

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

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused:
// the data behind a recovery point belongs to the service it came from.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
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

	if region := m.region.Load(); !reflect.DeepEqual(region, defaultRegionSettings()) {
		snap.Region = &region
	}
	m.mu.RUnlock()

	if global := m.global.Load(); global.Settings != nil {
		snap.Global = &global
	}

	b, err := snapshot.Encoded(snap)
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
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap backupSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("backup: parse snapshot: %w", err)
	}

	m.mu.Lock()

	restoreStore(m.vaults, snap.Vaults)
	restoreStore(m.plans, snap.Plans)
	restoreStore(m.selections, snap.Selections)
	m.restorePoints(snap.Points)
	restoreStore(m.holds, snap.Holds)
	restoreStore(m.frameworks, snap.Frameworks)
	restoreStore(m.reportPlans, snap.ReportPlans)
	restoreStore(m.testPlans, snap.TestPlans)
	restoreStore(m.testSels, snap.TestSels)
	m.restoreJobRecords(&snap)

	if snap.Region != nil {
		m.setRegionSettings(snap.Region)
	}

	m.mu.Unlock()

	if snap.Global != nil {
		m.account.setGlobalSettings(snap.Global)
	}

	return nil
}

// restorePoints stores the saved recovery points. A deletion that was under way
// when they were saved is not finished by anyone, so its mark is dropped.
func (m *Mock) restorePoints(saved map[string]pointRecord) {
	for arn := range saved {
		r := saved[arn]
		r.Deleting = false
		m.points.Set(arn, r)
	}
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
