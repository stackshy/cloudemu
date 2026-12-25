package k8sstatus_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
)

func decodeStatus(t *testing.T, rec *httptest.ResponseRecorder) metav1.Status {
	t.Helper()

	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", ct)
	}

	var st metav1.Status
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatalf("body not JSON: %v: %s", err, rec.Body.String())
	}

	if st.Kind != "Status" || st.APIVersion != "v1" || st.Status != metav1.StatusFailure {
		t.Fatalf("body missing Status envelope: %s", rec.Body.String())
	}

	if int(st.Code) != rec.Code {
		t.Fatalf("Status code %d, HTTP status %d", st.Code, rec.Code)
	}

	return st
}

func TestWriteHelpersStatusShapes(t *testing.T) {
	tests := []struct {
		name   string
		write  func(http.ResponseWriter)
		code   int
		reason metav1.StatusReason
	}{
		{"NotFound", func(w http.ResponseWriter) { k8sstatus.WriteNotFound(w, "msg") }, 404, metav1.StatusReasonNotFound},
		{"AlreadyExists", func(w http.ResponseWriter) { k8sstatus.WriteAlreadyExists(w, "msg") }, 409, metav1.StatusReasonAlreadyExists},
		{"BadRequest", func(w http.ResponseWriter) { k8sstatus.WriteBadRequest(w, "msg") }, 400, metav1.StatusReasonBadRequest},
		{"MethodNotAllowed", func(w http.ResponseWriter) { k8sstatus.WriteMethodNotAllowed(w, "msg") }, 405, metav1.StatusReasonMethodNotAllowed},
		{"Invalid", func(w http.ResponseWriter) { k8sstatus.WriteInvalid(w, "Pod", "p", "msg", nil) }, 422, metav1.StatusReasonInvalid},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			tt.write(rec)

			st := decodeStatus(t, rec)
			if rec.Code != tt.code || st.Reason != tt.reason || st.Message != "msg" {
				t.Fatalf("got %d %q %q, want %d %q msg", rec.Code, st.Reason, st.Message, tt.code, tt.reason)
			}
		})
	}
}

func TestWriteError(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		code   int
		reason metav1.StatusReason
	}{
		{"not found", cerrors.New(cerrors.NotFound, "k8s api: unknown cluster x"), 404, metav1.StatusReasonNotFound},
		{"internal", cerrors.New(cerrors.Internal, "k8s api: encode openapi: x"), 500, metav1.StatusReasonInternalError},
		{"quota", cerrors.New(cerrors.ResourceExhausted, "exceeded quota"), 403, metav1.StatusReasonForbidden},
		{"reason", cerrors.NewReason(cerrors.FailedPrecondition, string(metav1.StatusReasonExpired), "too old"), 410, metav1.StatusReasonExpired},
		{"plain error", errors.New("boom"), 500, metav1.StatusReasonInternalError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			k8sstatus.WriteError(rec, tt.err)

			st := decodeStatus(t, rec)
			if rec.Code != tt.code || st.Reason != tt.reason || st.Message != cerrors.Message(tt.err) {
				t.Fatalf("got %d %q %q, want %d %q %q", rec.Code, st.Reason, st.Message, tt.code, tt.reason, cerrors.Message(tt.err))
			}
		})
	}
}

// TestErrorsCoverEveryCode keeps the table complete: a new cerrors code needs
// its Kubernetes status here.
func TestErrorsCoverEveryCode(t *testing.T) {
	table := k8sstatus.Errors()

	for _, c := range cerrors.Codes() {
		if _, ok := table.Codes[c]; !ok {
			t.Errorf("no entry for %s", c)
		}
	}
}
