package firestore

import (
	"sort"
	"strings"
)

// defaultDatabaseID is the database every project can use without creating it.
const defaultDatabaseID = "(default)"

// tableSep separates the project, database and collection path parts of the
// table names the Firestore wire layer uses.
const tableSep = "\x00"

func databaseKey(project, database string) string { return project + tableSep + database }

// RegisterDatabase records that a named database was created through the admin
// API, so the data plane serves it.
//
//cloudemu:nointercept the Firestore admin handler records its database here; not a database driver call
func (m *Mock) RegisterDatabase(project, database string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.databases == nil {
		m.databases = make(map[string]bool)
	}

	m.databases[databaseKey(project, database)] = true
}

// DropDatabase forgets a database and deletes every document stored in it.
func (m *Mock) DropDatabase(project, database string) {
	m.mu.Lock()
	defer m.mu.Unlock()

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
	if database == defaultDatabaseID {
		return true
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.databases[databaseKey(project, database)]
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
