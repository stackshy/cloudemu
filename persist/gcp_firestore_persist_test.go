package persist_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	cloudemu "github.com/stackshy/cloudemu/v2"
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
	src, dst := cloudemu.NewGCP(), cloudemu.NewGCP()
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

// A snapshot from before values carried their kind still restores: timestamps of
// the commit, integers, and the named database it holds documents for.
func TestGCPFirestoreLegacySnapshotRestores(t *testing.T) {
	const legacy = `{"collections":{"p\u0000named\u0000c":{"config":{"Name":"p\u0000named\u0000c","PartitionKey":"\u0000id"},
		"items":{"d":{"\u0000id":"d","\u0000createTime":"2020-01-02T03:04:05.000001Z",
		"\u0000updateTime":"2020-01-02T03:04:05.000002Z","n":9007199254740993,"f":1.5,"s":"x"}}}}}`

	p := cloudemu.NewGCP()
	if err := p.Firestore.Restore(t.Context(), json.RawMessage(legacy)); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	srv := gcpserver.New(gcpserver.Drivers{Firestore: p.Firestore})
	code, body := doWire(t, srv, wireCall{method: http.MethodGet, path: fsDoc})

	for _, want := range []string{
		`"createTime":"2020-01-02T03:04:05.000001Z"`, `"updateTime":"2020-01-02T03:04:05.000002Z"`,
		`"n":{"integerValue":"9007199254740993"}`, `"f":{"doubleValue":1.5}`, `"s":{"stringValue":"x"}`,
	} {
		if code != http.StatusOK || !strings.Contains(body, want) {
			t.Errorf("legacy read = %d %s, missing %s", code, body, want)
		}
	}
}
