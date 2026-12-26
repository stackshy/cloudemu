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
