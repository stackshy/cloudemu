package driver

import (
	"crypto/sha256"
	"fmt"
	"strings"
)

// EventarcMatchPathPattern is the one eventFilter operator Eventarc defines.
const EventarcMatchPathPattern = "match-path-pattern"

// EventarcPubsubPublished is the event type of a trigger fed by a Pub/Sub topic.
const EventarcPubsubPublished = "google.cloud.pubsub.topic.v1.messagePublished"

// EventarcTriggerRef names a trigger by its backing bus and id.
type EventarcTriggerRef struct {
	Bus  string
	Name string
}

// EventarcBusNames are the backing event buses of the triggers of a project's
// location. Triggers saved before buses were per project are on the legacy one.
func EventarcBusNames(project, location string) (name, legacy string) {
	legacy = "eventarc-" + location

	return legacy + "." + project, legacy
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
