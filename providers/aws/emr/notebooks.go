package emr

import (
	"context"
	"maps"
	"slices"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

// Notebook execution statuses.
const (
	notebookStartPending = "START_PENDING"
	notebookStarting     = "STARTING"
	notebookRunning      = "RUNNING"
	notebookFinishing    = "FINISHING"
	notebookFinished     = "FINISHED"
	notebookStopPending  = "STOP_PENDING"
	notebookStopping     = "STOPPING"
	notebookStopped      = "STOPPED"
)

// notebookListWindow is how far back ListNotebookExecutions looks by default.
const notebookListWindow = 30 * 24 * time.Hour

// nextNotebookStatus returns the status that follows, or "" after a final one.
func nextNotebookStatus(status string) string {
	switch status {
	case notebookStartPending:
		return notebookStarting
	case notebookStarting:
		return notebookRunning
	case notebookRunning:
		return notebookFinishing
	case notebookFinishing:
		return notebookFinished
	case notebookStopPending:
		return notebookStopping
	case notebookStopping:
		return notebookStopped
	default:
		return ""
	}
}

// advanceNotebooks applies the due transitions of every notebook execution and
// reports whether any changed. The caller holds the provider mutex.
func (s *Mock) advanceNotebooks(now time.Time) bool {
	changed := false

	for _, n := range s.notebooks {
		for n.DueAt != nil && !n.DueAt.After(now) {
			at := *n.DueAt
			changed = true

			n.Status = nextNotebookStatus(n.Status)
			if nextNotebookStatus(n.Status) == "" {
				n.DueAt, n.End = nil, &at

				continue
			}

			due := at.Add(n.PhaseDuration)
			n.DueAt = &due
		}
	}

	return changed
}

func (s *Mock) notebook(id string) (*driver.NotebookExecution, error) {
	for _, n := range s.notebooks {
		if n.ID == id {
			return n, nil
		}
	}

	return nil, cerrors.Newf(cerrors.InvalidArgument, "Notebook execution id '%s' is not valid.", id)
}

func copyNotebook(in *driver.NotebookExecution) *driver.NotebookExecution {
	out := *in
	out.Tags = slices.Clone(in.Tags)
	out.End = copyPointer(in.End)
	out.DueAt = copyPointer(in.DueAt)
	out.ExecutionEngine = copyPointer(in.ExecutionEngine)
	out.NotebookS3Location = copyPointer(in.NotebookS3Location)
	out.OutputNotebookS3Location = copyPointer(in.OutputNotebookS3Location)
	out.EnvironmentVariables = maps.Clone(in.EnvironmentVariables)

	return &out
}

// StartNotebookExecution runs a notebook on a live cluster. No notebook code is
// executed: the execution only moves through its statuses to FINISHED.
func (s *Mock) StartNotebookExecution(ctx context.Context, in *driver.StartNotebookExecutionInput) (*driver.NotebookExecution, error) {
	if err := validateNotebook(in); err != nil {
		return nil, err
	}

	_, now, done := s.begin(ctx)
	defer done()

	if _, err := s.liveCluster(in.ExecutionEngine.ID); err != nil {
		return nil, err
	}

	id := s.newID("ex-")
	phase := s.phaseDuration()
	due := now.Add(phase)

	n := copyNotebook(&driver.NotebookExecution{
		ID:                        id,
		ARN:                       idgen.AWSARN("elasticmapreduce", s.region, s.accountID, "notebook-execution/"+id),
		Status:                    notebookStartPending,
		Start:                     now,
		NotebookExecutionSettings: in.NotebookExecutionSettings,
		PhaseDuration:             phase,
		DueAt:                     &due,
	})

	for _, t := range in.Tags {
		n.Tags = setTag(n.Tags, deref(t.Key), deref(t.Value))
	}

	s.notebooks = append(s.notebooks, n)
	s.advanceNotebooks(now)

	return copyNotebook(n), nil
}

func validateNotebook(in *driver.StartNotebookExecutionInput) error {
	switch {
	case in == nil || in.ExecutionEngine == nil || in.ExecutionEngine.ID == "":
		return nullMember("executionEngine")
	case in.ServiceRole == "":
		return nullMember("serviceRole")
	case in.NotebookS3Location == nil && (in.EditorID == "" || in.RelativePath == ""):
		return validationErrorf("Either NotebookS3Location or both EditorId and RelativePath must be specified.")
	}

	if err := validateEnum("executionEngine.type", in.ExecutionEngine.Type, "EMR"); err != nil {
		return err
	}

	return validateEnum("outputNotebookFormat", in.OutputNotebookFormat, "HTML")
}

// DescribeNotebookExecution returns a notebook execution by id.
func (s *Mock) DescribeNotebookExecution(ctx context.Context, id string) (*driver.NotebookExecution, error) {
	_, _, done := s.begin(ctx)
	defer done()

	n, err := s.notebook(id)
	if err != nil {
		return nil, err
	}

	return copyNotebook(n), nil
}

// StopNotebookExecution stops an execution that has not finished.
func (s *Mock) StopNotebookExecution(ctx context.Context, id string) error {
	_, now, done := s.begin(ctx)
	defer done()

	n, err := s.notebook(id)
	if err != nil {
		return err
	}

	switch n.Status {
	case notebookStopPending, notebookStopping:
		return nil
	}

	if nextNotebookStatus(n.Status) == "" {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"Notebook execution '%s' is in %s state and cannot be stopped.", id, n.Status)
	}

	due := now.Add(n.PhaseDuration)
	n.Status = notebookStopPending
	n.LastReason = "Execution is stopped by user request."
	n.DueAt = &due

	s.advanceNotebooks(now)

	return nil
}

// ListNotebookExecutions returns a page of the matching executions newest-first.
func (s *Mock) ListNotebookExecutions(
	ctx context.Context, f driver.NotebookExecutionFilter, marker string,
) ([]*driver.NotebookExecution, string, error) {
	_, now, done := s.begin(ctx)
	defer done()

	from, to := now.Add(-notebookListWindow), now
	if f.From != nil {
		from = *f.From
	}

	if f.To != nil {
		to = *f.To
	}

	out := []*driver.NotebookExecution{}

	for i := len(s.notebooks) - 1; i >= 0; i-- {
		n := s.notebooks[i]
		if n.Start.Before(from) || n.Start.After(to) || !matchesNotebook(f, n) {
			continue
		}

		out = append(out, copyNotebook(n))
	}

	return listPage(out, func(n *driver.NotebookExecution) []string { return []string{n.ID} }, pagination.Descending, marker, pageSize)
}

func matchesNotebook(f driver.NotebookExecutionFilter, n *driver.NotebookExecution) bool {
	return (f.EditorID == "" || n.EditorID == f.EditorID) &&
		(f.ExecutionEngineID == "" || n.ExecutionEngine.ID == f.ExecutionEngineID) &&
		(f.Status == "" || n.Status == f.Status)
}
