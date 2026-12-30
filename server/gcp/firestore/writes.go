package firestore

import (
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// errFromDriver converts a driver error to its Firestore wire form.
func errFromDriver(err error) *apiError {
	e := gcprest.Errors().Resolve(err)

	return &apiError{code: e.HTTP, status: e.Status, msg: cerrors.Message(err)}
}

// requestScope is the project and database an action URL addresses.
func requestScope(base string) firestorePath {
	p, _ := parseFirestorePath(base) // the database gate has checked the path
	return p
}

// checkDatabase refuses a data-plane request against a database that was never
// created, whatever it asks for.
func (h *Handler) checkDatabase(path string) error {
	parts := strings.Split(strings.TrimPrefix(path, "/v1/"), "/")

	const minParts = 4 // projects/{p}/databases/{db}
	if len(parts) < minParts || parts[0] != segProjects || parts[2] != segDatabases {
		return nil
	}

	database, _, _ := strings.Cut(parts[3], ":")

	return h.docs.CheckDatabase(parts[1], database)
}
