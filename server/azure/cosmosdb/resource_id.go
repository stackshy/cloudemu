package cosmosdb

import (
	"strings"
	"unicode/utf8"
)

// maxResourceIDLen is the longest database or container id Cosmos DB accepts,
// counted in Unicode characters rather than UTF-8 bytes.
const maxResourceIDLen = 255

// invalidResourceIDChars are the characters Cosmos DB forbids in resource ids.
// A "/" would also break the {account}/{db}/{coll} keys used internally, and
// the official SDKs also refuse tab, CR and LF anywhere in an id.
const invalidResourceIDChars = "/\\?#\t\r\n"

// validResourceID reports whether a non-empty database or container id is one
// real Cosmos DB would accept.
func validResourceID(id string) bool {
	// An id must not end with a space either; an internal or leading space is
	// fine, so this is a suffix check rather than another forbidden character.
	return utf8.RuneCountInString(id) <= maxResourceIDLen &&
		!strings.ContainsAny(id, invalidResourceIDChars) &&
		!strings.HasSuffix(id, " ")
}

// invalidResourceIDMessage is the error text for an id validResourceID rejects.
const invalidResourceIDMessage = `id must be at most 255 characters, must not contain /, \, ?, #, tab, CR or LF, ` +
	`and must not end with a space`
