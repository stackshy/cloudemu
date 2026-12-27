package chaos_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

// A wrapped Firestore backend still serves the admin API and refuses what the
// provider refuses, and injected faults still reach the documents.
func TestWrapDatabaseKeepsFirestoreSurface(t *testing.T) {
	const (
		databases = "/v1/projects/p/databases"
		docs      = databases + "/(default)/documents"
	)

	engine := chaos.New(config.RealClock{})
	defer engine.Stop()

	srv := gcpserver.New(gcpserver.Drivers{Firestore: chaos.WrapDatabase(cloudemu.NewGCP().Firestore, engine)})
	call := func(method, path, body string, want int, text string) {
		t.Helper()

		w := httptest.NewRecorder()
		srv.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))

		if w.Code != want || !strings.Contains(w.Body.String(), text) {
			t.Errorf("%s %s = %d %s, want %d containing %q", method, path, w.Code, w.Body, want, text)
		}
	}

	call(http.MethodPost, databases+"?databaseId=main-db", `{"locationId":"eur3"}`, http.StatusOK, "main-db")
	call(http.MethodPost, databases+"?databaseId=main-db", `{"locationId":"eur3"}`, http.StatusConflict, "already exists")
	call(http.MethodPost, databases+"?databaseId=other-db", `{}`, http.StatusBadRequest, "locationId is required")
	call(http.MethodPost, docs+"/c", `{"fields":{"__x__":{"integerValue":"1"}}}`, http.StatusBadRequest, "reserved")
	call(http.MethodPost, docs+":runAggregationQuery", `{"structuredAggregationQuery":{"structuredQuery":{"from":[{"collectionId":"c"}]},
		"aggregations":[{"alias":"n","count":{"upTo":"0"}}]}}`, http.StatusBadRequest, "must be greater than zero")

	call(http.MethodPost, docs+"/c?documentId=d", `{"fields":{"n":{"integerValue":"1"}}}`, http.StatusOK, "documents/c/d")
	engine.Apply(chaos.ServiceOutage("database", time.Minute))
	call(http.MethodGet, docs+"/c/d", "", http.StatusInternalServerError, "")

	if _, ok := chaos.WrapDatabase(cloudemu.NewAWS().DynamoDB, engine).(dbdriver.DocumentAdmin); ok {
		t.Error("a backend without documents gained DocumentAdmin")
	}
}

// A wrapped Firestore backend checks documents and field transforms on every
// write path as an unwrapped one does, and stores nothing it refuses. An
// injected fault fails the writes the rules accept.
func TestWrapDatabaseKeepsFirestoreWriteRules(t *testing.T) {
	const (
		docs     = "/v1/projects/p/databases/(default)/documents"
		target   = `"projects/p/databases/(default)/documents/c/d"`
		valid    = `{"n":{"integerValue":"1"}}`
		reserved = `{"__bad__":{"integerValue":"1"}}`
		latitude = `{"g":{"geoPointValue":{"latitude":900}}}`
	)

	engine := chaos.New(config.RealClock{})
	defer engine.Stop()

	srv := gcpserver.New(gcpserver.Drivers{Firestore: chaos.WrapDatabase(cloudemu.NewGCP().Firestore, engine)})
	call := func(method, path, body string, want int, text string) {
		t.Helper()

		w := httptest.NewRecorder()
		srv.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))

		if w.Code != want || !strings.Contains(w.Body.String(), text) {
			t.Errorf("%s %s %s = %d %s, want %d containing %q", method, path, body, w.Code, w.Body, want, text)
		}
	}
	writeAll := func(fields string, want int, text string) {
		t.Helper()

		call(http.MethodPost, docs+"/c?documentId=d", `{"fields":`+fields+`}`, want, text)
		call(http.MethodPatch, docs+"/c/d", `{"fields":`+fields+`}`, want, text)
		call(http.MethodPost, docs+":commit", `{"writes":[{"update":{"name":`+target+`,"fields":`+fields+`}}]}`, want, text)
	}
	transform := func(op string, want int, text string) {
		t.Helper()

		call(http.MethodPost, docs+":commit", `{"writes":[{"transform":{"document":`+target+
			`,"fieldTransforms":[{"fieldPath":"n",`+op+`}]}}]}`, want, text)
	}

	call(http.MethodPost, docs+"/c?documentId=a/b", `{}`, http.StatusBadRequest, "forward slash")
	call(http.MethodPatch, docs+"/c/__d__", `{}`, http.StatusBadRequest, "reserved")
	writeAll(reserved, http.StatusBadRequest, "__bad__")
	writeAll(latitude, http.StatusBadRequest, "latitude 900")
	transform(`"increment":{"stringValue":"x"}`, http.StatusBadRequest, "must be an integer or a double")
	transform(`"setToServerValue":"BOGUS"`, http.StatusBadRequest, "BOGUS")
	transform(`"setToServerValue":"","increment":{"integerValue":"2"}`, http.StatusBadRequest, "exactly one")
	call(http.MethodGet, docs+"/c/d", "", http.StatusNotFound, "NOT_FOUND")

	writeAll(valid, http.StatusOK, "")
	transform(`"increment":{"integerValue":"2"}`, http.StatusOK, "")
	call(http.MethodGet, docs+"/c/d", "", http.StatusOK, `"integerValue":"3"`)

	engine.Apply(chaos.ServiceOutage("database", time.Minute))
	call(http.MethodPost, docs+"/c?documentId=new", `{"fields":`+valid+`}`, http.StatusInternalServerError, "")
	writeAll(valid, http.StatusInternalServerError, "")
	transform(`"increment":{"integerValue":"2"}`, http.StatusInternalServerError, "")
	transform(`"setToServerValue":"REQUEST_TIME"`, http.StatusInternalServerError, "")
}

// Databases of the other clouds have no document rules, wrapped or not.
func TestWrapDatabaseAddsNoDocumentRules(t *testing.T) {
	engine := chaos.New(config.RealClock{})
	defer engine.Stop()

	for name, inner := range map[string]dbdriver.Database{
		"DynamoDB": cloudemu.NewAWS().DynamoDB,
		"CosmosDB": cloudemu.NewAzure().CosmosDB,
	} {
		wrapped := chaos.WrapDatabase(inner, engine)

		if _, ok := wrapped.(dbdriver.DocumentValidator); ok {
			t.Errorf("wrapped %s gained DocumentValidator", name)
		}

		if _, ok := wrapped.(dbdriver.DocumentAdmin); ok {
			t.Errorf("wrapped %s gained DocumentAdmin", name)
		}
	}
}
