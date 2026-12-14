package transfer

import (
	"context"
	"regexp"

	"github.com/stackshy/cloudemu/v2/services/transfer/driver"
)

const (
	maxWorkflowSteps   = 8
	maxDescriptionLen  = 256
	maxWorkflowTags    = 50
	maxLogDestinations = 1
	maxStepNameLen     = 30
)

var (
	descriptionRe = regexp.MustCompile(`^[\w- ]*$`)
	stepNameRe    = regexp.MustCompile(`^[\w-]*$`)
)

// CreateWorkflow creates a workflow and returns its generated WorkflowID.
//
//nolint:gocritic // hugeParam: taken by value to match the driver interface / copy semantics
func (m *Mock) CreateWorkflow(_ context.Context, in driver.Workflow) (string, error) {
	if err := validateWorkflow(&in); err != nil {
		return "", err
	}

	id := newWorkflowID()
	in.WorkflowID = id
	in.Arn = m.workflowARN(id)

	m.workflows.Set(id, copyWorkflow(in))

	if len(in.Tags) > 0 {
		m.storeTags(in.Arn, in.Tags)
	}

	return id, nil
}

// DescribeWorkflow returns a deep copy of a workflow. Tags are read from the
// shared tag map so TagResource/UntagResource changes are reflected.
func (m *Mock) DescribeWorkflow(_ context.Context, workflowID string) (*driver.Workflow, error) {
	w, ok := m.workflows.Get(workflowID)
	if !ok {
		return nil, notFound("workflow %s does not exist", workflowID)
	}

	out := copyWorkflow(w)

	m.tagsMu.RLock()
	out.Tags = copyStringMap(m.tags[w.Arn])
	m.tagsMu.RUnlock()

	return &out, nil
}

// DeleteWorkflow removes a workflow and its tags. Servers that still reference
// it are left untouched, as the Transfer API does not block the delete.
func (m *Mock) DeleteWorkflow(_ context.Context, workflowID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	w, ok := m.workflows.Get(workflowID)
	if !ok {
		return notFound("workflow %s does not exist", workflowID)
	}

	m.workflows.Delete(workflowID)
	m.deleteTags(w.Arn)

	return nil
}

// ListWorkflows returns workflow summaries sorted by WorkflowID.
func (m *Mock) ListWorkflows(_ context.Context, page driver.Pagination) ([]driver.ListedWorkflow, string, error) {
	keys := sortedKeys(m.workflows.Keys())
	all := make([]driver.ListedWorkflow, 0, len(keys))

	for _, id := range keys {
		w, ok := m.workflows.Get(id)
		if !ok {
			continue
		}

		all = append(all, driver.ListedWorkflow{Arn: w.Arn, Description: w.Description, WorkflowID: w.WorkflowID})
	}

	return paginate(all, page)
}

// checkWorkflowDetails verifies that every workflow a server references exists
// and that each trigger carries at most one workflow with an execution role.
func (m *Mock) checkWorkflowDetails(wd *driver.WorkflowDetails) error {
	if wd == nil {
		return nil
	}

	for _, list := range [][]driver.WorkflowDetail{wd.OnUpload, wd.OnPartialUpload} {
		if len(list) > 1 {
			return invalidRequest("at most one workflow is allowed per trigger")
		}

		for _, d := range list {
			if d.ExecutionRole == "" || !roleValid(d.ExecutionRole) {
				return invalidRequest("workflow ExecutionRole must be an IAM role ARN")
			}

			if _, ok := m.workflows.Get(d.WorkflowID); !ok {
				return notFound("workflow %s does not exist", d.WorkflowID)
			}
		}
	}

	return nil
}

func validateWorkflow(in *driver.Workflow) error {
	if err := validateWorkflowLimits(in); err != nil {
		return err
	}

	for _, list := range [][]driver.WorkflowStep{in.Steps, in.OnExceptionSteps} {
		for i := range list {
			if err := validateStep(&list[i]); err != nil {
				return err
			}
		}
	}

	return nil
}

func validateWorkflowLimits(in *driver.Workflow) error {
	if len(in.Description) > maxDescriptionLen || !descriptionRe.MatchString(in.Description) {
		return invalidRequest("Description must match [\\w- ]* and be at most %d characters", maxDescriptionLen)
	}

	if in.Steps == nil {
		return invalidRequest("Steps is required")
	}

	if len(in.Steps) > maxWorkflowSteps || len(in.OnExceptionSteps) > maxWorkflowSteps {
		return invalidRequest("at most %d steps are allowed", maxWorkflowSteps)
	}

	if len(in.StructuredLogDestinations) > maxLogDestinations {
		return invalidRequest("at most %d StructuredLogDestinations is allowed", maxLogDestinations)
	}

	if len(in.Tags) > maxWorkflowTags {
		return invalidRequest("at most %d tags are allowed", maxWorkflowTags)
	}

	return nil
}

// stepNamers maps a step type to a reader of its details Name; the bool is
// false when the matching details struct is unset.
var stepNamers = map[string]func(*driver.WorkflowStep) (string, bool){ //nolint:gochecknoglobals // immutable dispatch table
	driver.StepTypeCopy: func(s *driver.WorkflowStep) (string, bool) {
		return nameOf(s.Copy != nil, func() string { return s.Copy.Name })
	},
	driver.StepTypeCustom: func(s *driver.WorkflowStep) (string, bool) {
		return nameOf(s.Custom != nil, func() string { return s.Custom.Name })
	},
	driver.StepTypeDecrypt: func(s *driver.WorkflowStep) (string, bool) {
		return nameOf(s.Decrypt != nil, func() string { return s.Decrypt.Name })
	},
	driver.StepTypeDelete: func(s *driver.WorkflowStep) (string, bool) {
		return nameOf(s.Delete != nil, func() string { return s.Delete.Name })
	},
	driver.StepTypeTag: func(s *driver.WorkflowStep) (string, bool) {
		return nameOf(s.Tag != nil, func() string { return s.Tag.Name })
	},
}

func nameOf(present bool, get func() string) (string, bool) {
	if !present {
		return "", false
	}

	return get(), true
}

// validateStep checks the step type is known and its matching details are set.
func validateStep(s *driver.WorkflowStep) error {
	namer, ok := stepNamers[s.Type]
	if !ok {
		return invalidRequest("invalid workflow step type %q", s.Type)
	}

	name, present := namer(s)
	if !present {
		return invalidRequest("%s step requires its step details", s.Type)
	}

	if len(name) > maxStepNameLen || !stepNameRe.MatchString(name) {
		return invalidRequest("step Name must match [\\w-]* and be at most %d characters", maxStepNameLen)
	}

	return nil
}
