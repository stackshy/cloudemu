package wire_test

import (
	"flag"
	"net/http"
	"path/filepath"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
)

// TestErrorsMatrixGolden pins what each shared codec mapper answers today for
// every cerrors code, in testdata/errors_matrix/<codec>.golden. The codec
// tables replace these mappers; a commit may change only the codes it names.
// The -update flag is declared by errors_test.go in package wire.
func TestErrorsMatrixGolden(t *testing.T) {
	codecs := []struct {
		name  string
		write func(w http.ResponseWriter, r *http.Request, err error)
	}{
		{"azurearm", func(w http.ResponseWriter, _ *http.Request, err error) { azurearm.WriteCErr(w, err) }},
		{"gcprest", func(w http.ResponseWriter, _ *http.Request, err error) { gcprest.WriteCErr(w, err) }},
		{"ocirest", ocirest.WriteDriverError},
	}

	codes := []cerrors.Code{
		cerrors.NotFound, cerrors.AlreadyExists, cerrors.InvalidArgument, cerrors.FailedPrecondition, cerrors.PermissionDenied,
		cerrors.Throttled, cerrors.Internal, cerrors.Unimplemented, cerrors.ResourceExhausted, cerrors.Unavailable,
		cerrors.Unauthenticated, cerrors.Aborted,
	}

	for _, codec := range codecs {
		t.Run(codec.name, func(t *testing.T) {
			cases := make([]servetest.ErrorCase, 0, len(codes))

			for _, code := range codes {
				cases = append(cases, servetest.ErrorCase{
					Section: servetest.ErrorSectionCodes,
					Name:    code.String(),
					Write: func(w http.ResponseWriter, r *http.Request) {
						codec.write(w, r, cerrors.New(code, servetest.ErrorGoldenMessage))
					},
				})
			}

			path := filepath.Join("testdata", "errors_matrix", codec.name+".golden")
			servetest.CheckErrorsGolden(t, path, flag.Lookup("update").Value.String() == "true", cases)
		})
	}
}
