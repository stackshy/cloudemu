package firestore

import (
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

// documentsNamed reads document resource names, all of which have to belong to
// one database.
func documentsNamed(project, database string, names ...string) ([]driver.FirestoreDocument, error) {
	out := make([]driver.FirestoreDocument, len(names))

	for i, name := range names {
		owner, doc, err := splitDocumentName(name)
		if err != nil {
			return nil, err
		}

		if owner != driver.FirestoreDatabaseName(project, database) {
			return nil, cerrors.Newf(cerrors.InvalidArgument, "Resource name %q does not belong to database %q.",
				name, driver.FirestoreDatabaseName(project, database))
		}

		out[i] = doc
	}

	return out, nil
}

// splitDocumentName splits a document's resource name into the name of its
// database and its place there. A subcollection is part of the collection.
func splitDocumentName(name string) (database string, doc driver.FirestoreDocument, err error) {
	const (
		databaseParts = 4 // projects/{p}/databases/{db}
		firstPart     = 5 // after documents
	)

	parts := strings.Split(name, "/")
	if len(parts) <= firstPart || parts[0] != "projects" || parts[2] != "databases" || parts[databaseParts] != "documents" {
		return "", doc, cerrors.Newf(cerrors.InvalidArgument, "invalid document name: %s", name)
	}

	segs := parts[firstPart:]
	for len(segs) > 0 && segs[len(segs)-1] == "" {
		segs = segs[:len(segs)-1]
	}

	if len(segs) == 0 || len(segs)%2 != 0 {
		return "", doc, cerrors.Newf(cerrors.InvalidArgument, "missing document id in name: %s", name)
	}

	doc.Collection, doc.ID = strings.Join(segs[:len(segs)-1], "/"), segs[len(segs)-1]

	return strings.Join(parts[:databaseParts], "/"), doc, nil
}

// namedWrites returns writes with the document each Name stands for.
func namedWrites(project, database string, writes []driver.FirestoreWrite) ([]driver.FirestoreWrite, error) {
	out := append([]driver.FirestoreWrite{}, writes...)

	for i := range out {
		if out[i].Name == "" && out[i].Collection != "" {
			continue
		}

		docs, err := documentsNamed(project, database, out[i].Name)
		if err != nil {
			return nil, err
		}

		if out[i].Collection == "" {
			out[i].FirestoreDocument = docs[0]
		}
	}

	return out, nil
}

// joinPath joins two path segments with "/", either of which may be empty.
func joinPath(a, b string) string {
	if a == "" || b == "" {
		return a + b
	}

	return a + "/" + b
}
