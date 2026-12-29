package resourcemanager

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"unicode/utf8"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	lienPrefix    = "liens/"
	projectPrefix = "projects/"

	// maxLienText is the length limit of a lien's reason and origin.
	// https://cloud.google.com/resource-manager/reference/rest/v1/liens
	maxLienText = 200
)

func copyLien(l *driver.Lien) *driver.Lien {
	cp := *l
	cp.Restrictions = slices.Clone(l.Restrictions)

	return &cp
}

// lienProject resolves the parent of a lien. Caller holds the lock.
func (m *Mock) lienProject(parent string) (*driver.Project, error) {
	id, ok := strings.CutPrefix(parent, projectPrefix)
	if !ok || id == "" || strings.Contains(id, "/") {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "Invalid lien parent %q: want projects/{project}.", parent)
	}

	return m.mutable(id)
}

func validateLien(l *driver.Lien) error {
	if len(l.Restrictions) == 0 {
		return cerrors.New(cerrors.InvalidArgument, "A lien needs at least one restriction.")
	}

	for _, r := range l.Restrictions {
		if r != driver.RestrictionProjectDelete {
			return cerrors.Newf(cerrors.InvalidArgument, "Liens do not support the restriction %q.", r)
		}
	}

	for field, v := range map[string]string{"reason": l.Reason, "origin": l.Origin} {
		if utf8.RuneCountInString(v) > maxLienText {
			return cerrors.Newf(cerrors.InvalidArgument, "The %s of a lien has at most %d characters.", field, maxLienText)
		}
	}

	return nil
}

// CreateLien puts a lien on the project in names as its parent.
func (m *Mock) CreateLien(_ context.Context, in *driver.Lien) (*driver.Lien, error) {
	if err := validateLien(in); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	p, err := m.lienProject(in.Parent)
	if err != nil {
		return nil, err
	}

	if p.State != driver.StateActive {
		return nil, notActive(p)
	}

	l := copyLien(in)
	l.Name = lienPrefix + "p" + p.Number + "-l" + idgen.UUID()
	l.Parent = projectPrefix + p.Number
	l.Created = m.clock.Now()
	m.st.Liens[l.Name] = l

	return copyLien(l), nil
}

// GetLien returns the lien of that name.
func (m *Mock) GetLien(_ context.Context, name string) (*driver.Lien, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	l, ok := m.st.Liens[name]
	if !ok {
		return nil, lienNotFound(name)
	}

	return copyLien(l), nil
}

// ListLiens returns the liens of the project parent names, oldest first.
func (m *Mock) ListLiens(_ context.Context, parent string) ([]*driver.Lien, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	p, err := m.lienProject(parent)
	if err != nil {
		return nil, err
	}

	return m.liensOf(p), nil
}

// DeleteLien removes the lien of that name.
func (m *Mock) DeleteLien(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.st.Liens[name]; !ok {
		return lienNotFound(name)
	}

	delete(m.st.Liens, name)

	return nil
}

// liensOf returns the liens of p, oldest first. Caller holds the lock.
func (m *Mock) liensOf(p *driver.Project) []*driver.Lien {
	out := []*driver.Lien{}

	for _, l := range m.st.Liens {
		if l.Parent == projectPrefix+p.Number {
			out = append(out, copyLien(l))
		}
	}

	slices.SortFunc(out, func(a, b *driver.Lien) int {
		return cmp.Or(a.Created.Compare(b.Created), cmp.Compare(a.Name, b.Name))
	})

	return out
}

// CheckDelete implements scope.DeleteGuard: a lien keeps its project.
//
//cloudemu:nointercept a step of DeleteProject, no Resource Manager operation
func (m *Mock) CheckDelete(_ context.Context, s scope.Scope) error {
	m.mu.RLock()
	defer m.mu.RUnlock()

	p, err := m.lookup(s.Project)
	if err != nil {
		return nil //nolint:nilerr // the delete itself reports the missing project
	}

	liens := m.liensOf(p)
	if len(liens) == 0 {
		return nil
	}

	by := ""
	if o := liens[0].Origin; o != "" {
		by = " by [" + o + "]"
	}

	return cerrors.NewReasonf(cerrors.FailedPrecondition, driver.ReasonProjectHasLien,
		"A lien to prevent deletion was placed on the project%s. Remove the lien to allow deletion.", by)
}

func lienNotFound(name string) error {
	return cerrors.Newf(cerrors.NotFound, "Lien '%s' not found.", strings.TrimPrefix(name, lienPrefix))
}
