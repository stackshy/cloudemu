package resourcemanager

import (
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"sync"
	"time"
)

const (
	stateActive          = "ACTIVE"
	stateDeleteRequested = "DELETE_REQUESTED"

	minProjectIDLen = 6
	maxProjectIDLen = 30
	minNameLen      = 4
	maxNameLen      = 30
	maxLabels       = 64

	// numberBase seeds generated project numbers so they look like real
	// 12-digit numbers and never collide with the implicit project's number.
	numberBase = 549260000000

	opIDBase = 1000000000

	reasonCondition = "conditionNotMet"
)

var projectIDRe = regexp.MustCompile(`^[a-z][a-z0-9-]*[a-z0-9]$`)

// parentRef is a project's parent resource: an organization or a folder.
type parentRef struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// project is one project record the handler owns.
type project struct {
	ID      string
	Number  string
	Name    string
	Parent  *parentRef
	Labels  map[string]string
	State   string
	Created time.Time
	Updated time.Time
	Deleted time.Time
}

// opRecord is a completed long-running operation and the project it produced.
type opRecord struct {
	kind    string // operation name prefix: pc (v1 create), cp, up, dp, ud, mp (v3)
	project *project
}

// store holds the projects and operations. Projects not in the map are
// implicit: every other GCP service in the emulator accepts any project id,
// so projects.get keeps reporting an unknown id as ACTIVE.
type store struct {
	mu       sync.RWMutex
	projects map[string]*project
	ops      map[string]opRecord
	seq      int64
	now      func() time.Time
}

func newStore() *store {
	return &store{projects: map[string]*project{}, ops: map[string]opRecord{}, now: time.Now}
}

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

func (s *store) implicit(id string) *project {
	t := s.now()

	return &project{ID: id, Number: projectNumber, Name: id, State: stateActive, Created: t, Updated: t}
}

// get returns the project, synthesizing an ACTIVE one for an unknown id.
func (s *store) get(id string) *project {
	s.mu.RLock()
	defer s.mu.RUnlock()

	p := *s.lookup(id)

	return &p
}

// lookup resolves an id or a project number. Caller holds the lock.
func (s *store) lookup(idOrNumber string) *project {
	if p, ok := s.projects[idOrNumber]; ok {
		return p
	}

	for _, p := range s.projects {
		if p.Number == idOrNumber {
			return p
		}
	}

	return s.implicit(idOrNumber)
}

// create registers a new ACTIVE project. The id stays reserved after deletion.
func (s *store) create(in *project) (*project, *apiError) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.projects[in.ID]; ok {
		return nil, &apiError{http.StatusConflict, "alreadyExists", "project " + in.ID + " already exists"}
	}

	s.seq++
	t := s.now()

	if in.Name == "" {
		in.Name = in.ID
	}

	in.Number = fmt.Sprintf("%d", numberBase+s.seq)
	in.State, in.Created, in.Updated = stateActive, t, t
	s.projects[in.ID] = in
	out := *in

	return &out, nil
}

// materialize stores the implicit project so a lifecycle change can stick.
func (s *store) materialize(id string) *project {
	p := s.lookup(id)
	if _, ok := s.projects[p.ID]; !ok {
		s.projects[p.ID] = p
	}

	return p
}

// update applies a change to an ACTIVE project.
func (s *store) update(id string, apply func(*project)) (*project, *apiError) {
	s.mu.Lock()
	defer s.mu.Unlock()

	p := s.materialize(id)
	if p.State != stateActive {
		return nil, &apiError{http.StatusBadRequest, reasonCondition, "project " + p.ID + " is not ACTIVE: " + p.State}
	}

	apply(p)
	p.Updated = s.now()
	out := *p

	return &out, nil
}

// remove moves the project to DELETE_REQUESTED. It is idempotent.
func (s *store) remove(id string) *project {
	s.mu.Lock()
	defer s.mu.Unlock()

	p := s.materialize(id)
	if p.State == stateActive {
		p.State = stateDeleteRequested
		p.Deleted = s.now()
		p.Updated = p.Deleted
	}

	out := *p

	return &out
}

// undelete restores a DELETE_REQUESTED project to ACTIVE.
func (s *store) undelete(id string) (*project, *apiError) {
	s.mu.Lock()
	defer s.mu.Unlock()

	p := s.materialize(id)
	if p.State != stateDeleteRequested {
		return nil, &apiError{http.StatusBadRequest, reasonCondition, "project " + p.ID + " is not in DELETE_REQUESTED state"}
	}

	p.State, p.Deleted = stateActive, time.Time{}
	p.Updated = s.now()
	out := *p

	return &out, nil
}

// list returns the stored projects that keep() accepts, in id order.
func (s *store) list(keep func(*project) bool) []*project {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]*project, 0, len(s.projects))

	for _, p := range s.projects {
		if keep(p) {
			cp := *p
			out = append(out, &cp)
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })

	return out
}

// record stores a completed operation and returns its resource name.
func (s *store) record(rec opRecord) string {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.seq++
	name := fmt.Sprintf("operations/%s.%d", rec.kind, opIDBase+s.seq)
	s.ops[name] = rec

	return name
}

func (s *store) operation(name string) (opRecord, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	rec, ok := s.ops[name]

	return rec, ok
}
