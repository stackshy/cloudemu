package athena

import (
	"context"
	"regexp"
	"sort"

	"github.com/stackshy/cloudemu/v2/services/athena/driver"
)

const (
	maxQueryStatementLen = 262144
	maxDescriptionLen    = 1024
	maxStatementNameLen  = 256
	maxBatchPreparedGet  = 256
	maxBatchGet          = 50
)

// statementNamePattern is the documented StatementName pattern.
var statementNamePattern = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_@:]{1,256}$`)

// preparedKey is the store key of a prepared statement, scoped to a workgroup.
func preparedKey(workGroup, name string) string { return workGroup + keySep + name }

// validatePreparedName checks a statement name and workgroup name.
func validatePreparedName(workGroup, name string) error {
	if !statementNamePattern.MatchString(name) || len(name) > maxStatementNameLen {
		return invalidRequest("Prepared statement name %q is invalid. It must match %s", name, statementNamePattern.String())
	}

	if workGroup == "" {
		return invalidRequest("WorkGroup is required")
	}

	return nil
}

// validatePreparedBody checks the statement text and description limits.
func validatePreparedBody(ps *driver.PreparedStatement) error {
	if ps.QueryStatement == "" || len(ps.QueryStatement) > maxQueryStatementLen {
		return invalidRequest("QueryStatement must be between 1 and %d characters", maxQueryStatementLen)
	}

	if len(ps.Description) > maxDescriptionLen {
		return invalidRequest("Description must be at most %d characters", maxDescriptionLen)
	}

	return nil
}

func (m *Mock) requireWorkGroup(name string) error {
	if _, ok := m.workGroups.Get(name); !ok {
		return notFoundRequest("WorkGroup %s is not found", name)
	}

	return nil
}

// CreatePreparedStatement stores a prepared statement in a workgroup.
//
//nolint:gocritic // hugeParam: taken by value to match the driver interface
func (m *Mock) CreatePreparedStatement(_ context.Context, ps driver.PreparedStatement) error {
	if err := validatePreparedName(ps.WorkGroup, ps.StatementName); err != nil {
		return err
	}

	if err := validatePreparedBody(&ps); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.requireWorkGroup(ps.WorkGroup); err != nil {
		return err
	}

	key := preparedKey(ps.WorkGroup, ps.StatementName)
	if _, ok := m.preparedStatements.Get(key); ok {
		return invalidRequest("Prepared statement %s already exists in workgroup %s", ps.StatementName, ps.WorkGroup)
	}

	ps.LastModifiedTime = m.now()
	m.preparedStatements.Set(key, ps)

	return nil
}

// GetPreparedStatement returns a prepared statement.
func (m *Mock) GetPreparedStatement(_ context.Context, workGroup, name string) (*driver.PreparedStatement, error) {
	if err := validatePreparedName(workGroup, name); err != nil {
		return nil, err
	}

	if err := m.requireWorkGroup(workGroup); err != nil {
		return nil, err
	}

	ps, ok := m.preparedStatements.Get(preparedKey(workGroup, name))
	if !ok {
		return nil, resourceNotFound("Prepared statement %s not found in workgroup %s", name, workGroup)
	}

	return &ps, nil
}

// UpdatePreparedStatement replaces a statement's text and description.
//
//nolint:gocritic // hugeParam: taken by value to match the driver interface
func (m *Mock) UpdatePreparedStatement(_ context.Context, ps driver.PreparedStatement) error {
	if err := validatePreparedName(ps.WorkGroup, ps.StatementName); err != nil {
		return err
	}

	if err := validatePreparedBody(&ps); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.requireWorkGroup(ps.WorkGroup); err != nil {
		return err
	}

	key := preparedKey(ps.WorkGroup, ps.StatementName)
	if _, ok := m.preparedStatements.Get(key); !ok {
		return resourceNotFound("Prepared statement %s not found in workgroup %s", ps.StatementName, ps.WorkGroup)
	}

	ps.LastModifiedTime = m.now()
	m.preparedStatements.Set(key, ps)

	return nil
}

// DeletePreparedStatement removes a prepared statement.
func (m *Mock) DeletePreparedStatement(_ context.Context, workGroup, name string) error {
	if err := validatePreparedName(workGroup, name); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.requireWorkGroup(workGroup); err != nil {
		return err
	}

	if !m.preparedStatements.Delete(preparedKey(workGroup, name)) {
		return resourceNotFound("Prepared statement %s not found in workgroup %s", name, workGroup)
	}

	return nil
}

// ListPreparedStatements lists a workgroup's statements sorted by name.
func (m *Mock) ListPreparedStatements(
	_ context.Context, workGroup string, page driver.Pagination,
) ([]driver.PreparedStatement, string, error) {
	if workGroup == "" {
		return nil, "", invalidRequest("WorkGroup is required")
	}

	if err := m.requireWorkGroup(workGroup); err != nil {
		return nil, "", err
	}

	items := make([]driver.PreparedStatement, 0)

	for _, ps := range m.preparedStatements.All() {
		if ps.WorkGroup == workGroup {
			items = append(items, ps)
		}
	}

	sort.Slice(items, func(i, j int) bool { return items[i].StatementName < items[j].StatementName })

	return paginate(items, page)
}

// BatchGetPreparedStatement returns the statements found and the missing names.
func (m *Mock) BatchGetPreparedStatement(
	_ context.Context, workGroup string, names []string,
) ([]driver.PreparedStatement, []driver.UnprocessedID, error) {
	if len(names) == 0 || len(names) > maxBatchPreparedGet {
		return nil, nil, invalidRequest("PreparedStatementNames must contain between 1 and %d names", maxBatchPreparedGet)
	}

	if workGroup == "" {
		return nil, nil, invalidRequest("WorkGroup is required")
	}

	if err := m.requireWorkGroup(workGroup); err != nil {
		return nil, nil, err
	}

	found := make([]driver.PreparedStatement, 0, len(names))
	missing := make([]driver.UnprocessedID, 0)

	for _, name := range names {
		if ps, ok := m.preparedStatements.Get(preparedKey(workGroup, name)); ok {
			found = append(found, ps)

			continue
		}

		missing = append(missing, driver.UnprocessedID{
			ID:           name,
			ErrorCode:    driver.UnprocessedResourceNotFound,
			ErrorMessage: "Prepared statement " + name + " not found in workgroup " + workGroup,
		})
	}

	return found, missing, nil
}

// preparedKeysForWorkGroup lists store keys of a workgroup's prepared statements.
func (m *Mock) preparedKeysForWorkGroup(workGroup string) []string {
	var out []string

	for key, ps := range m.preparedStatements.All() {
		if ps.WorkGroup == workGroup {
			out = append(out, key)
		}
	}

	return out
}
