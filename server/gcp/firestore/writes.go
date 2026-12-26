package firestore

import (
	"fmt"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// errFromDriver converts a driver error to its Firestore wire form.
func errFromDriver(err error) *apiError {
	e := gcprest.RPCErrors().Resolve(err)

	return &apiError{code: e.HTTP, status: e.Status, msg: cerrors.Message(err)}
}

// requestScope is the project and database an action URL addresses.
func requestScope(base string) firestorePath {
	p, _ := parseFirestorePath(base) // the database gate has checked the path
	return p
}

// checkNames rejects a document name outside the request's project and database.
func checkNames(scope firestorePath, names ...string) *apiError {
	for _, name := range names {
		p, _, err := splitDocumentName(name)
		if err != nil {
			return invalidArgument(err.Error())
		}

		if p.namespacePrefix() != scope.namespacePrefix() {
			return invalidArgument(fmt.Sprintf("Resource name %q does not belong to database %q.",
				name, "projects/"+scope.project+"/databases/"+scope.database))
		}
	}

	return nil
}

// databaseRegistry is implemented by a backing store that tracks which named
// databases exist.
type databaseRegistry interface {
	DatabaseExists(project, database string) bool
}

// databaseExists reports whether calls may target a database. A backing store
// that does not track databases serves every one.
func (h *Handler) databaseExists(project, database string) bool {
	reg, ok := h.db.(databaseRegistry)

	return !ok || reg.DatabaseExists(project, database)
}

// checkDatabase rejects a data-plane request against a database that was never
// created.
func (h *Handler) checkDatabase(w http.ResponseWriter, path string) bool {
	parts := strings.Split(strings.TrimPrefix(path, "/v1/"), "/")

	const minParts = 4 // projects/{p}/databases/{db}
	if len(parts) < minParts || parts[0] != segProjects || parts[2] != segDatabases {
		return true
	}

	database, _, _ := strings.Cut(parts[3], ":")
	if h.databaseExists(parts[1], database) {
		return true
	}

	writeError(w, http.StatusNotFound, statusNotFound,
		"The database "+database+" does not exist for project "+parts[1])

	return false
}
