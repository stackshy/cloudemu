package cosmosdb

import "strings"

// maxResourceIDLen is the longest database or container id Cosmos DB accepts.
const maxResourceIDLen = 255

// invalidResourceIDChars are the characters Cosmos DB forbids in resource ids.
// A "/" would also break the {account}/{db}/{coll} keys used internally.
const invalidResourceIDChars = `/\?#`

// validResourceID reports whether a non-empty database or container id is one
// real Cosmos DB would accept.
func validResourceID(id string) bool {
	return len(id) <= maxResourceIDLen && !strings.ContainsAny(id, invalidResourceIDChars)
}

// invalidResourceIDMessage is the error text for an id validResourceID rejects.
const invalidResourceIDMessage = `id must be at most 255 characters and must not contain /, \, ? or #`
