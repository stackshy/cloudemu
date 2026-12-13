package cloudwatch

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/fxamacker/cbor/v2"
)

// TestWriteDriverErrInternalShape checks that an unexpected failure goes out
// as the modeled InternalServiceFault with the InternalServiceError query code,
// over both rpc-v2-cbor and awsJson1_0.
func TestWriteDriverErrInternalShape(t *testing.T) {
	boom := errors.New("boom")

	rec := httptest.NewRecorder()
	writeDriverErr(rec, boom)

	var out map[string]any
	if err := cbor.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if rec.Code != http.StatusInternalServerError || out["__type"] != "InternalServiceFault" {
		t.Fatalf("cbor: status %d __type %v", rec.Code, out["__type"])
	}

	if got := rec.Header().Get(queryErrorHeader); got != "InternalServiceError;Receiver" {
		t.Fatalf("cbor %s = %q", queryErrorHeader, got)
	}

	jrec := httptest.NewRecorder()
	writeDriverErr(&jsonWriter{w: jrec}, boom)

	if got := jrec.Header().Get(errTypeHeader); got != "InternalServiceFault" {
		t.Fatalf("json %s = %q", errTypeHeader, got)
	}

	if got := jrec.Header().Get(queryErrorHeader); got != "InternalServiceError;Receiver" {
		t.Fatalf("json %s = %q", queryErrorHeader, got)
	}
}
