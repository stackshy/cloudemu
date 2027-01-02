package persist_test

import (
	"net/http"
	"strings"
	"testing"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/persist"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

const (
	fsDB  = "/v1/projects/p/databases/named"
	fsDoc = fsDB + "/documents/c/d"
)

// everyFirestoreValue has one field of each Value type, with the edge cases that
// a plain JSON round-trip loses.
const everyFirestoreValue = `{"fields":{
	"null":{"nullValue":null},"bool":{"booleanValue":false},"str":{"stringValue":""},
	"int":{"integerValue":"9007199254740993"},"min":{"integerValue":"-9223372036854775808"},
	"whole":{"doubleValue":2},"frac":{"doubleValue":1.5},"nan":{"doubleValue":"NaN"},
	"inf":{"doubleValue":"Infinity"},"ninf":{"doubleValue":"-Infinity"},
	"ts":{"timestampValue":"2001-02-03T04:05:06.789Z"},"bytes":{"bytesValue":"AAEC/w=="},
	"nobytes":{"bytesValue":""},
	"ref":{"referenceValue":"projects/p/databases/named/documents/c/other"},
	"geo":{"geoPointValue":{"latitude":-12.5,"longitude":100}},
	"arr":{"arrayValue":{"values":[{"integerValue":"1"},{"timestampValue":"2001-02-03T04:05:06Z"}]}},
	"noarr":{"arrayValue":{}},"nomap":{"mapValue":{}},
	"map":{"mapValue":{"fields":{"in":{"mapValue":{"fields":{"r":{"referenceValue":"x"},"d":{"doubleValue":3}}}}}}}
}}`

func TestGCPFirestoreTypesAndAdminRecordsPersist(t *testing.T) {
	src, dst := cloudemu.NewGCP(config.WithGCPProjects("p")), cloudemu.NewGCP(config.WithGCPProjects("p"))
	before := gcpserver.New(gcpserver.Drivers{Firestore: src.Firestore})
	after := gcpserver.New(gcpserver.Drivers{Firestore: dst.Firestore})

	for _, c := range []wireCall{
		{http.MethodPost, "/v1/projects/p/databases?databaseId=named",
			`{"locationId":"eur3","realtimeUpdatesMode":"REALTIME_UPDATES_MODE_ENABLED"}`},
		{http.MethodPatch, fsDoc, everyFirestoreValue},
		{http.MethodPost, fsDB + "/collectionGroups/c/indexes",
			`{"fields":[{"fieldPath":"a","order":"ASCENDING"},{"fieldPath":"b","arrayConfig":"CONTAINS"}]}`},
		{http.MethodPatch, fsDB + "/collectionGroups/c/fields/ts", `{"ttlConfig":{}}`},
	} {
		if code, body := doWire(t, before, c); code != http.StatusOK {
			t.Fatalf("%s %s = %d %s", c.method, c.path, code, body)
		}
	}

	roundTrip(t, "gcp", persist.Services{"firestore": src.Firestore}, persist.Services{"firestore": dst.Firestore})
	assertSameReads(t, before, after, []string{
		fsDoc, fsDB + "/collectionGroups/c/indexes", fsDB + "/collectionGroups/c/fields/ts",
	})

	// The database's earliestVersionTime tracks the current time, so compare
	// the stored attributes only.
	code, body := doWire(t, after, wireCall{method: http.MethodGet, path: fsDB})
	for _, want := range []string{`"locationId":"eur3"`, `"realtimeUpdatesMode":"REALTIME_UPDATES_MODE_ENABLED"`} {
		if code != http.StatusOK || !strings.Contains(body, want) {
			t.Errorf("GET database after restore = %d %s, missing %s", code, body, want)
		}
	}
}
