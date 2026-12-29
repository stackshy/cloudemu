package awsjson

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// TestWriteErrorSetsErrortypeHeader guards that the shared awsJson error
// writers stamp the X-Amzn-Errortype header (not just the __type body). botocore
// and the AWS CLI read this header to resolve the modeled exception type, so the
// awsJson1.x services that use these helpers (DynamoDB, SQS, Step Functions,
// etc.) must emit it or those clients cannot recognize the error.
func TestWriteErrorSetsErrortypeHeader(t *testing.T) {
	const errType = "ResourceNotFoundException"

	t.Run("WriteCErr", func(t *testing.T) {
		rec := httptest.NewRecorder()
		WriteCErr(rec, Errors(), cerrors.New(cerrors.NotFound, "no such thing"))

		if got := rec.Header().Get("X-Amzn-Errortype"); got != errType {
			t.Fatalf("X-Amzn-Errortype = %q, want %q", got, errType)
		}

		assertTypeInBody(t, rec.Body.Bytes(), errType)
	})

	t.Run("writeErrorQueryCompat", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeErrorQueryCompat(rec, Entry{Status: 400, Type: errType, QueryCode: "QueueDoesNotExist;Sender"}, "gone")

		if got := rec.Header().Get("X-Amzn-Errortype"); got != errType {
			t.Fatalf("X-Amzn-Errortype = %q, want %q", got, errType)
		}
		// The pre-existing query-compat header must still be present.
		if got := rec.Header().Get("x-amzn-query-error"); got != "QueueDoesNotExist;Sender" {
			t.Fatalf("x-amzn-query-error = %q, want %q", got, "QueueDoesNotExist;Sender")
		}
	})

	t.Run("WriteErrorFields", func(t *testing.T) {
		rec := httptest.NewRecorder()
		WriteErrorFields(rec, Entry{Status: 400, Type: errType}, "conflict", map[string]any{"Item": map[string]any{}})

		if got := rec.Header().Get("X-Amzn-Errortype"); got != errType {
			t.Fatalf("X-Amzn-Errortype = %q, want %q", got, errType)
		}
	})
}

func assertTypeInBody(t *testing.T, body []byte, want string) {
	t.Helper()

	var decoded map[string]any
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}

	if decoded["__type"] != want {
		t.Fatalf("body __type = %v, want %q", decoded["__type"], want)
	}
}
