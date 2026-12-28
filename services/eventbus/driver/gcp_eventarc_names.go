package driver

import (
	"crypto/sha256"
	"fmt"
	"strings"
)

// EventarcMatchPathPattern is the one eventFilter operator Eventarc defines.
const EventarcMatchPathPattern = "match-path-pattern"

// EventarcTriggerRef names a trigger by its backing bus and id.
type EventarcTriggerRef struct {
	Bus  string
	Name string
}

const (
	maxEventarcIDLen  = 63
	transportSuffixes = 1000
)

// ValidEventarcID reports whether id can name an Eventarc resource: a letter
// followed by letters, digits or hyphens, at most 63 characters, not ending in
// a hyphen.
func ValidEventarcID(id string) bool {
	if id == "" || len(id) > maxEventarcIDLen || strings.HasSuffix(id, "-") {
		return false
	}

	for i, c := range id {
		if !isLetter(c) && (i == 0 || (c != '-' && (c < '0' || c > '9'))) {
			return false
		}
	}

	return true
}

func isLetter(c rune) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// EventarcTransportName builds the id of a Pub/Sub topic or subscription Eventarc
// manages: "eventarc-<base>-<3 digits>", the digits derived from the owner uid.
func EventarcTransportName(base, uid string) string {
	sum := sha256.Sum256([]byte(uid))
	n := (int(sum[0])<<8 | int(sum[1])) % transportSuffixes

	return fmt.Sprintf("eventarc-%s-%03d", base, n)
}
