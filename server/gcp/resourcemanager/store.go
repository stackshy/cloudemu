package resourcemanager

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rm "github.com/stackshy/cloudemu/v2/providers/gcp/resourcemanager"
)

const (
	stateActive          = rm.StateActive
	stateDeleteRequested = rm.StateDeleteRequested

	minProjectIDLen = 6
	maxProjectIDLen = 30
	minNameLen      = 4
	maxNameLen      = 30
	maxLabels       = 64

	reasonCondition = "conditionNotMet"
)

var projectIDRe = regexp.MustCompile(`^[a-z][a-z0-9-]*[a-z0-9]$`)

type (
	parentRef = rm.Parent
	project   = rm.Project
	opRecord  = rm.Op
)

// store adapts the provider-level project store (which persist snapshots) to
// wire errors. A project id it does not hold is implicit and reads ACTIVE.
type store struct{ m *rm.Mock }

// apiError carries an HTTP status and canonical reason to the wire.
type apiError struct {
	status int
	reason string
	msg    string
}

func invalid(format string, a ...any) *apiError {
	return &apiError{http.StatusBadRequest, "invalid", fmt.Sprintf(format, a...)}
}

func validateID(id string) *apiError {
	if len(id) < minProjectIDLen || len(id) > maxProjectIDLen || !projectIDRe.MatchString(id) {
		return invalid("project_id %q is invalid: must be 6 to 30 lowercase letters, digits or hyphens, "+
			"start with a letter and not end with a hyphen", id)
	}

	return nil
}

func validateParent(p *parentRef) *apiError {
	if p == nil {
		return nil
	}

	if (p.Type != "organization" && p.Type != "folder") || p.ID == "" {
		return invalid("invalid parent: type must be organization or folder with an id")
	}

	return nil
}

func validateLabels(l map[string]string) *apiError {
	if len(l) > maxLabels {
		return invalid("a project can have at most %d labels", maxLabels)
	}

	return nil
}

func validateName(n string) *apiError {
	if n != "" && (len(n) < minNameLen || len(n) > maxNameLen) {
		return invalid("name must be between %d and %d characters", minNameLen, maxNameLen)
	}

	return nil
}

func (s *store) get(id string) *project { return s.m.Get(id) }

func (s *store) create(in *project) (*project, *apiError) {
	p, err := s.m.Create(in)

	return p, wireErr(err)
}

func (s *store) update(id string, apply func(*project)) (*project, *apiError) {
	p, err := s.m.Update(id, apply)

	return p, wireErr(err)
}

func (s *store) remove(id string) *project { return s.m.Remove(id) }

func (s *store) undelete(id string) (*project, *apiError) {
	p, err := s.m.Undelete(id)

	return p, wireErr(err)
}

func (s *store) list(keep func(*project) bool) []*project { return s.m.List(keep) }

func (s *store) record(rec opRecord) string { return s.m.Record(rec) }

func (s *store) operation(name string) (opRecord, bool) { return s.m.Operation(name) }

// wireErr maps a provider error to its HTTP status and canonical reason.
func wireErr(err error) *apiError {
	if err == nil {
		return nil
	}

	var ce *cerrors.Error
	if !errors.As(err, &ce) {
		return &apiError{http.StatusInternalServerError, "internal", err.Error()}
	}

	if ce.Code == cerrors.AlreadyExists {
		return &apiError{http.StatusConflict, "alreadyExists", ce.Message}
	}

	return &apiError{http.StatusBadRequest, reasonCondition, ce.Message}
}
