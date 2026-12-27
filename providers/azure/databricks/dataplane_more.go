package databricks

import (
	"context"
	"slices"
	"sort"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

// --- job runs ---

// GetRun returns a run by ID.
func (m *Mock) GetRun(_ context.Context, workspaceID string, runID int64) (*driver.Run, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	run, ok := m.runs.Get(ws.key(jobKey(runID)))
	if !ok {
		return nil, errors.Newf(errors.NotFound, "run %d not found", runID)
	}

	result := *run

	return &result, nil
}

// ListRuns lists runs, optionally filtered by job ID (0 = all).
func (m *Mock) ListRuns(_ context.Context, workspaceID string, jobID int64) ([]driver.Run, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	out := listWorkspace(m.runs, ws)
	if jobID != 0 {
		out = slices.DeleteFunc(out, func(run driver.Run) bool { return run.JobID != jobID })
	}

	sort.SliceStable(out, func(i, j int) bool { return out[i].RunID < out[j].RunID })

	return out, nil
}

// CancelRun marks a run canceled.
func (m *Mock) CancelRun(_ context.Context, workspaceID string, runID int64) error {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return err
	}
	defer done()

	run, ok := m.runs.Get(ws.key(jobKey(runID)))
	if !ok {
		return errors.Newf(errors.NotFound, "run %d not found", runID)
	}

	updated := *run
	updated.LifeCycleState = driver.RunTerminated
	updated.ResultState = driver.ResultCanceled
	updated.StateMessage = "Run canceled"
	m.runs.Set(ws.key(jobKey(runID)), &updated)

	return nil
}

// GetRunOutput returns a completed run's output.
func (m *Mock) GetRunOutput(_ context.Context, workspaceID string, runID int64) (*driver.RunOutput, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	run, ok := m.runs.Get(ws.key(jobKey(runID)))
	if !ok {
		return nil, errors.Newf(errors.NotFound, "run %d not found", runID)
	}

	return &driver.RunOutput{Run: *run, NotebookResult: "ok"}, nil
}

// SubmitRun creates a one-time run (not tied to a stored job) and returns its
// run ID. The run completes synchronously.
func (m *Mock) SubmitRun(_ context.Context, workspaceID, runName string) (int64, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return 0, err
	}
	defer done()

	runID := m.runSeq.Add(1)
	now := m.opts.Clock.Now().UTC().UnixMilli()
	m.runs.Set(ws.key(jobKey(runID)), &driver.Run{
		RunID:          runID,
		RunName:        runName,
		LifeCycleState: driver.RunTerminated,
		ResultState:    driver.ResultSuccess,
		StateMessage:   "Run completed",
		StartTime:      now,
		EndTime:        now,
	})

	return runID, nil
}

// CancelAllRuns cancels every run belonging to a job.
func (m *Mock) CancelAllRuns(_ context.Context, workspaceID string, jobID int64) error {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return err
	}
	defer done()

	rangeWorkspace(m.runs, ws, func(id string, run *driver.Run) {
		if run.JobID != jobID {
			return
		}

		updated := *run
		updated.LifeCycleState = driver.RunTerminated
		updated.ResultState = driver.ResultCanceled
		m.runs.Set(ws.key(id), &updated)
	})

	return nil
}

// DeleteRun removes a run by ID.
func (m *Mock) DeleteRun(_ context.Context, workspaceID string, runID int64) error {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return err
	}
	defer done()

	if !m.runs.Delete(ws.key(jobKey(runID))) {
		return errors.Newf(errors.NotFound, "run %d not found", runID)
	}

	return nil
}

// RepairRun triggers a repair of a run and returns the new repair ID.
func (m *Mock) RepairRun(_ context.Context, workspaceID string, runID int64) (int64, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return 0, err
	}
	defer done()

	if !m.runs.Has(ws.key(jobKey(runID))) {
		return 0, errors.Newf(errors.NotFound, "run %d not found", runID)
	}

	return m.runSeq.Add(1), nil
}

// --- cluster policies ---

// CreateClusterPolicy creates a cluster policy.
func (m *Mock) CreateClusterPolicy(_ context.Context, workspaceID string, cfg driver.ClusterPolicyConfig) (*driver.ClusterPolicy, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	if cfg.Name == "" {
		return nil, errors.New(errors.InvalidArgument, "policy name is required")
	}

	id := idgen.GenerateID("policy-")
	policy := &driver.ClusterPolicy{
		PolicyID:           id,
		Name:               cfg.Name,
		Definition:         cfg.Definition,
		Description:        cfg.Description,
		MaxClustersPerUser: cfg.MaxClustersPerUser,
		CreatorUserName:    "emulator@cloudemu.dev",
		CreatedAt:          m.opts.Clock.Now().UTC().UnixMilli(),
	}
	m.policies.Set(ws.key(id), policy)

	result := *policy

	return &result, nil
}

// GetClusterPolicy returns a cluster policy by ID.
func (m *Mock) GetClusterPolicy(_ context.Context, workspaceID, policyID string) (*driver.ClusterPolicy, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	policy, ok := m.policies.Get(ws.key(policyID))
	if !ok {
		return nil, errors.Newf(errors.NotFound, "cluster policy %q not found", policyID)
	}

	result := *policy

	return &result, nil
}

// EditClusterPolicy updates a cluster policy's mutable fields.
func (m *Mock) EditClusterPolicy(_ context.Context, workspaceID, policyID string, cfg driver.ClusterPolicyConfig) error {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return err
	}
	defer done()

	policy, ok := m.policies.Get(ws.key(policyID))
	if !ok {
		return errors.Newf(errors.NotFound, "cluster policy %q not found", policyID)
	}

	updated := *policy
	updated.Name = cfg.Name
	updated.Definition = cfg.Definition
	updated.Description = cfg.Description
	updated.MaxClustersPerUser = cfg.MaxClustersPerUser
	m.policies.Set(ws.key(policyID), &updated)

	return nil
}

// DeleteClusterPolicy deletes a cluster policy by ID.
func (m *Mock) DeleteClusterPolicy(_ context.Context, workspaceID, policyID string) error {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return err
	}
	defer done()

	if !m.policies.Delete(ws.key(policyID)) {
		return errors.Newf(errors.NotFound, "cluster policy %q not found", policyID)
	}

	return nil
}

// ListClusterPolicies lists all cluster policies.
func (m *Mock) ListClusterPolicies(_ context.Context, workspaceID string) ([]driver.ClusterPolicy, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	return listWorkspace(m.policies, ws), nil
}

// --- libraries ---

// InstallLibraries marks libraries installed on a cluster.
func (m *Mock) InstallLibraries(_ context.Context, workspaceID, clusterID string, libs []driver.LibrarySpec) error {
	return m.setLibraries(workspaceID, clusterID, libs, driver.LibraryInstalled)
}

// UninstallLibraries marks libraries for removal on the next restart.
func (m *Mock) UninstallLibraries(_ context.Context, workspaceID, clusterID string, libs []driver.LibrarySpec) error {
	return m.setLibraries(workspaceID, clusterID, libs, driver.LibraryUninstallOnRestart)
}

func (m *Mock) setLibraries(workspaceID, clusterID string, libs []driver.LibrarySpec, status string) error {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return err
	}
	defer done()

	if !m.clusters.Has(ws.key(clusterID)) {
		return errors.Newf(errors.NotFound, "cluster %q not found", clusterID)
	}

	m.mergeMu.Lock()
	defer m.mergeMu.Unlock()

	statuses, _ := m.libraries.Get(ws.key(clusterID))
	current := cloneStatuses(statuses)

	for i := range libs {
		current = upsertLibrary(current, &libs[i], status)
	}

	m.libraries.Set(ws.key(clusterID), current)

	return nil
}

// ClusterLibraryStatuses returns the library statuses for one cluster.
func (m *Mock) ClusterLibraryStatuses(_ context.Context, workspaceID, clusterID string) ([]driver.LibraryStatus, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	if !m.clusters.Has(ws.key(clusterID)) {
		return nil, errors.Newf(errors.NotFound, "cluster %q not found", clusterID)
	}

	statuses, _ := m.libraries.Get(ws.key(clusterID))

	return cloneStatuses(statuses), nil
}

// AllClusterLibraryStatuses returns library statuses across all clusters.
func (m *Mock) AllClusterLibraryStatuses(_ context.Context, workspaceID string) ([]driver.ClusterLibraryStatuses, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	out := []driver.ClusterLibraryStatuses{}

	rangeWorkspace(m.libraries, ws, func(clusterID string, statuses []driver.LibraryStatus) {
		out = append(out, driver.ClusterLibraryStatuses{ClusterID: clusterID, Statuses: cloneStatuses(statuses)})
	})

	return out, nil
}

// libraryKey returns a stable identity for a library spec.
func libraryKey(l *driver.LibrarySpec) string {
	return l.Jar + "|" + l.Egg + "|" + l.Whl + "|" + l.PypiPackage + "|" + l.MavenCoordinates + "|" + l.Cran
}

func upsertLibrary(list []driver.LibraryStatus, lib *driver.LibrarySpec, status string) []driver.LibraryStatus {
	for i := range list {
		if libraryKey(&list[i].Library) == libraryKey(lib) {
			list[i].Status = status

			return list
		}
	}

	return append(list, driver.LibraryStatus{Library: *lib, Status: status})
}

func cloneStatuses(in []driver.LibraryStatus) []driver.LibraryStatus {
	if in == nil {
		return nil
	}

	out := make([]driver.LibraryStatus, len(in))
	copy(out, in)

	return out
}
