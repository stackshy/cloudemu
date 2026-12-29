package firestore

import (
	"sort"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

// tableSep separates the project, database and collection path parts of the
// table names the Firestore wire layer uses.
const tableSep = "\x00"

func databaseKey(project, database string) string { return project + tableSep + database }

// dropDatabase forgets a database and deletes every document stored in it.
// Caller must hold m.mu.
func (m *Mock) dropDatabase(project, database string) {
	delete(m.databases, databaseKey(project, database))

	prefix := databaseKey(project, database) + tableSep

	for name := range m.collections {
		if strings.HasPrefix(name, prefix) {
			delete(m.collections, name)
		}
	}
}

// DatabaseExists reports whether the data plane may serve a database. The
// (default) database always exists; a named one must have been created.
//
//cloudemu:nointercept a lookup of the data plane; not a database driver call
func (m *Mock) DatabaseExists(project, database string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.databaseExists(project, database)
}

// CheckDatabase implements driver.FirestoreDocuments.
//
//cloudemu:nointercept a check of a request that makes its own driver call
func (m *Mock) CheckDatabase(project, database string) error {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.checkDatabase(project, database)
}

// checkDatabase is CheckDatabase for a caller that holds m.mu.
func (m *Mock) checkDatabase(project, database string) error {
	if m.databaseExists(project, database) {
		return nil
	}

	return cerrors.Newf(cerrors.NotFound, "The database %s does not exist for project %s", database, project)
}

// databaseExists is DatabaseExists for a caller that holds m.mu.
func (m *Mock) databaseExists(project, database string) bool {
	return database == driver.FirestoreDefaultDatabase || m.databases[databaseKey(project, database)]
}

// databaseList returns the registered databases in a stable order. Caller must
// hold m.mu.
func (m *Mock) databaseList() []string {
	out := make([]string, 0, len(m.databases))
	for k := range m.databases {
		out = append(out, k)
	}

	sort.Strings(out)

	return out
}
