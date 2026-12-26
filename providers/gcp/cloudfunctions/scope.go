package cloudfunctions

import (
	"regexp"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// A function is stored under the name it was created with. The REST API creates
// it by its resource name, projects/*/locations/*/functions/*, so one id can name
// a function in each project and location. The Go library may create it by the
// bare id: such a function has no location, so every resource name that ends in
// its id reaches it and nothing else can take the id.

var functionResourcePattern = regexp.MustCompile(`^projects/[^/]+/locations/[^/]+/functions/([^/]+)$`)

// functionID returns the function id in a resource name. Any other name is an id
// already.
func functionID(name string) string {
	if m := functionResourcePattern.FindStringSubmatch(name); m != nil {
		return m[1]
	}

	return name
}

// functionARN is the resource name of a function. One created by its bare id has
// a name without a location.
func (m *Mock) functionARN(name string) string {
	if functionResourcePattern.MatchString(name) {
		return name
	}

	return idgen.GCPID(m.opts.ProjectID, "functions", name)
}

// lookup finds a function by its resource name or its id, returning the key it
// is stored under. An id that names a function in several places is ambiguous.
func (m *Mock) lookup(name string) (string, funcData, error) {
	id := functionID(name)

	for _, key := range []string{name, id} {
		if fd, ok := m.funcs.Get(key); ok {
			return key, fd, nil
		}
	}

	if name == id {
		scoped := m.funcs.Filter(func(key string, _ funcData) bool { return functionID(key) == id })
		if len(scoped) > 1 {
			return "", funcData{}, cerrors.Newf(cerrors.InvalidArgument,
				"function id %s names a function in %d locations; use its resource name", id, len(scoped))
		}

		for key := range scoped {
			return key, scoped[key], nil
		}
	}

	return "", funcData{}, cerrors.Newf(cerrors.NotFound, "function %s not found", id)
}

// claim stores a new function unless its name is taken, reporting whether it did.
// A bare id is taken by a function with that id anywhere, and takes it from all.
func (m *Mock) claim(name string, fd *funcData) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	return !m.nameTaken(name) && m.funcs.SetIfAbsent(name, *fd)
}

func (m *Mock) nameTaken(name string) bool {
	id := functionID(name)
	if name != id {
		return m.funcs.Has(name) || m.funcs.Has(id)
	}

	return m.funcs.Any(func(key string, _ funcData) bool { return functionID(key) == id })
}

// handlerFor returns the Go handler of the function stored under key: the one
// registered for its resource name, else the one registered for its id.
func (m *Mock) handlerFor(key string) driver.HandlerFunc {
	m.handlersMu.RLock()
	defer m.handlersMu.RUnlock()

	if h := m.handlers[key]; h != nil {
		return h
	}

	return m.handlers[functionID(key)]
}

// restoredName is the key of a function in a snapshot. Older snapshots keyed
// every function by its id; the document of one the REST API created holds its
// resource name.
func (m *Mock) restoredName(key string) string {
	if functionID(key) != key {
		return key
	}

	name := key

	for _, doc := range m.docs.Keys() {
		_, resource, _ := strings.Cut(doc, "/")
		if resource == name || !functionResourcePattern.MatchString(resource) || functionID(resource) != key {
			continue
		}

		if name != key {
			return key
		}

		name = resource
	}

	return name
}
