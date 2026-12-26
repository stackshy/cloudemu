package sigv4

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func TestWritePresignErr(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{cerrors.New(cerrors.PermissionDenied, "x"), http.StatusForbidden, "AccessDenied"},
		{cerrors.NewReason(cerrors.PermissionDenied, "SignatureDoesNotMatch", "x"), http.StatusForbidden, "SignatureDoesNotMatch"},
		{cerrors.New(cerrors.NotFound, "x"), http.StatusNotFound, "NoSuchKey"},
		{cerrors.New(cerrors.Unimplemented, "x"), http.StatusNotImplemented, "NotImplemented"},
		{errors.New("x"), http.StatusInternalServerError, "InternalError"},
	} {
		w := httptest.NewRecorder()
		WritePresignErr(w, tc.err)

		if body := w.Body.String(); w.Code != tc.status || !strings.Contains(body, "<Error><Code>"+tc.code+"</Code>") {
			t.Errorf("%v: %d %s, want %d %s", tc.err, w.Code, body, tc.status, tc.code)
		}
	}
}
