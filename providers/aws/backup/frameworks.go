package backup

import (
	"context"
	"regexp"
	"unicode/utf8"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

// maxAuditDescription is the longest framework or report plan description.
const maxAuditDescription = 1024

// auditNamePattern is the constraint on framework and report plan names.
var auditNamePattern = regexp.MustCompile(`^[a-zA-Z][_a-zA-Z0-9]{0,255}$`)

func validateAuditName(field, name string) error {
	if name == "" {
		return missingParam(field + " is required")
	}

	if !auditNamePattern.MatchString(name) {
		return invalidParam("Invalid %s: %s", field, name)
	}

	return nil
}

func validateDescription(description string) error {
	if utf8.RuneCountInString(description) > maxAuditDescription {
		return invalidParam("The description must be at most %d characters", maxAuditDescription)
	}

	return nil
}

func validateControls(controls []driver.FrameworkControl) error {
	if len(controls) == 0 {
		return missingParam("FrameworkControls is required")
	}

	for i := range controls {
		if controls[i].ControlName == "" {
			return missingParam("ControlName is required")
		}

		if s := controls[i].ControlScope; s != nil && len(s.Tags) > 1 {
			return invalidParam("ControlScope of %s must have at most one tag", controls[i].ControlName)
		}
	}

	return nil
}

func copyControls(in []driver.FrameworkControl) []driver.FrameworkControl {
	out := make([]driver.FrameworkControl, len(in))

	for i := range in {
		out[i] = driver.FrameworkControl{
			ControlName:            in[i].ControlName,
			ControlInputParameters: append([]driver.ControlInputParameter(nil), in[i].ControlInputParameters...),
		}

		if s := in[i].ControlScope; s != nil {
			out[i].ControlScope = &driver.ControlScope{
				ComplianceResourceIDs:   copyStrings(s.ComplianceResourceIDs),
				ComplianceResourceTypes: copyStrings(s.ComplianceResourceTypes),
				Tags:                    copyTags(s.Tags),
			}
		}
	}

	return out
}

func copyFramework(f *driver.Framework) *driver.Framework {
	out := *f
	out.Status = driver.FrameworkActive
	out.DeploymentStatus = driver.DeploymentCompleted
	out.Controls = copyControls(f.Controls)
	out.Tags = copyTags(f.Tags)

	return &out
}

// CreateFramework creates an audit framework.
func (m *Mock) CreateFramework(_ context.Context, in *driver.Framework) (*driver.Framework, error) {
	in = orEmpty(in)

	if err := validateAuditName("FrameworkName", in.Name); err != nil {
		return nil, err
	}

	if err := validateDescription(in.Description); err != nil {
		return nil, err
	}

	if err := validateControls(in.Controls); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if existing, ok := m.frameworks.Get(in.Name); ok {
		if in.IdempotencyToken != "" && existing.IdempotencyToken == in.IdempotencyToken {
			return copyFramework(&existing), nil
		}

		return nil, alreadyExists("Framework %s already exists", in.Name)
	}

	f := copyFramework(in)
	f.Arn = m.arn(kindFramework, in.Name+"-"+idgen.UUID())
	f.CreationTime = m.now()
	m.frameworks.Set(in.Name, *f)

	return copyFramework(f), nil
}

// DescribeFramework returns a framework by name.
func (m *Mock) DescribeFramework(_ context.Context, name string) (*driver.Framework, error) {
	f, ok := m.frameworks.Get(name)
	if !ok {
		return nil, notFound("Framework %s not found", name)
	}

	return copyFramework(&f), nil
}

// UpdateFramework replaces the description or controls of a framework.
func (m *Mock) UpdateFramework(_ context.Context, in *driver.UpdateFrameworkInput) (*driver.Framework, error) {
	in = orEmpty(in)

	m.mu.Lock()
	defer m.mu.Unlock()

	f, ok := m.frameworks.Get(in.Name)
	if !ok {
		return nil, notFound("Framework %s not found", in.Name)
	}

	if in.Description != nil {
		if err := validateDescription(*in.Description); err != nil {
			return nil, err
		}

		f.Description = *in.Description
	}

	if in.Controls != nil {
		if err := validateControls(in.Controls); err != nil {
			return nil, err
		}

		f.Controls = copyControls(in.Controls)
	}

	m.frameworks.Set(in.Name, f)

	return copyFramework(&f), nil
}

// DeleteFramework deletes a framework by name.
func (m *Mock) DeleteFramework(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.frameworks.Delete(name) {
		return notFound("Framework %s not found", name)
	}

	return nil
}

// ListFrameworks returns a page of the frameworks ordered by name.
func (m *Mock) ListFrameworks(_ context.Context, page driver.Page) (frameworks []*driver.Framework, nextToken string, err error) {
	return listCopies(m.frameworks.SortedValues(), copyFramework, page)
}

// listCopies returns a page of alias-free copies of stored values.
func listCopies[T any](stored []T, clone func(*T) *T, page driver.Page) (items []*T, nextToken string, err error) {
	out := make([]*T, 0, len(stored))
	for i := range stored {
		out = append(out, clone(&stored[i]))
	}

	return pageOf(out, page)
}
