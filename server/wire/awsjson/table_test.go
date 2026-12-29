package awsjson

import (
	"net/http/httptest"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

// TestRESTErrorsCoverEveryCode: every code has its own answer, and only
// Internal is a 500.
func TestRESTErrorsCoverEveryCode(t *testing.T) {
	errs := RESTErrors()

	for _, code := range cerrors.Codes() {
		e, ok := errs.Codes[code]
		if !ok || e.Type == "" {
			t.Errorf("%s has no answer", code)
		}

		if (e.Status == 500) != (code == cerrors.Internal) {
			t.Errorf("%s answers %d; only Internal is a 500", code, e.Status)
		}
	}
}

// TestWriteCErrQueryCode: an entry with a QueryCode answers the legacy code in
// its header, any other entry sends no such header.
func TestWriteCErrQueryCode(t *testing.T) {
	errs := Errors().With(wire.Table[Entry]{Codes: map[cerrors.Code]Entry{
		cerrors.Throttled: {Status: 400, Type: "RequestThrottled", QueryCode: "RequestThrottled;Sender"},
	}})

	for code, want := range map[cerrors.Code]string{cerrors.Throttled: "RequestThrottled;Sender", cerrors.NotFound: ""} {
		rec := httptest.NewRecorder()
		WriteCErr(rec, errs, cerrors.New(code, "slow down"))

		if got := rec.Header().Get("X-Amzn-Query-Error"); got != want {
			t.Errorf("%s: X-Amzn-Query-Error = %q, want %q", code, got, want)
		}
	}
}
