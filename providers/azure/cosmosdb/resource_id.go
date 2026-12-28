package cosmosdb

import (
	"strings"
	"unicode/utf8"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// maxResourceIDLen is the longest database or container id Cosmos DB accepts,
// counted in characters, not bytes.
const maxResourceIDLen = 255

// invalidResourceIDChars are the characters Cosmos DB forbids in resource ids.
// A "/" would also break the {account}/{db}/{coll} keys.
const invalidResourceIDChars = `/\?#`

const invalidResourceIDMessage = `id must be at most 255 characters and must not contain /, \, ? or #`

func validResourceID(id string) bool {
	return utf8.RuneCountInString(id) <= maxResourceIDLen && !strings.ContainsAny(id, invalidResourceIDChars)
}

func checkID(kind, id string) error {
	if id == "" {
		return cerrors.New(cerrors.InvalidArgument, kind+" id required")
	}

	if !validResourceID(id) {
		return cerrors.New(cerrors.InvalidArgument, invalidResourceIDMessage)
	}

	return nil
}

// CheckDatabaseID refuses a missing or invalid database id.
func (*Meta) CheckDatabaseID(id string) error { return checkID("database", id) }

// CheckContainerID refuses a missing or invalid container id.
func (*Meta) CheckContainerID(id string) error { return checkID("container", id) }

// CheckResourceNames checks the id in the body of an ARM request and the name
// in its path: a client can send a valid id with an invalid name.
func (*Meta) CheckResourceNames(id, name string) error {
	if id == "" {
		return cerrors.New(cerrors.InvalidArgument, "properties.resource.id is required")
	}

	if !validResourceID(id) || !validResourceID(name) {
		return cerrors.NewReason(cerrors.InvalidArgument, reasonBadRequest, invalidResourceIDMessage)
	}

	return nil
}
