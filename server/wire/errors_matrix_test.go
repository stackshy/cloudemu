package wire_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/awscbor"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	"github.com/stackshy/cloudemu/v2/server/wire/awsrestxml"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/server/wire/azurestorage"
	"github.com/stackshy/cloudemu/v2/server/wire/distribution"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/server/wire/gcsxml"
	"github.com/stackshy/cloudemu/v2/server/wire/grpcstatus"
	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
	"github.com/stackshy/cloudemu/v2/server/wire/oauth2"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	"github.com/stackshy/cloudemu/v2/server/wire/ocmrest"
)

// TestGuardCodecCoversEveryCode: every codec answers every cerrors code as its
// testdata/errors_matrix/<codec>.golden says, answers 500 only for Internal
// and sends cerrors.Message as the message. A commit may change only the codes
// it names.
func TestGuardCodecCoversEveryCode(t *testing.T) {
	codecs := []struct {
		name  string
		write func(w http.ResponseWriter, r *http.Request, err error)
	}{
		{"awsjson-rest", func(w http.ResponseWriter, _ *http.Request, err error) {
			awsjson.WriteRESTCErr(w, awsjson.RESTErrors(), err)
		}},
		{"awsjson", func(w http.ResponseWriter, _ *http.Request, err error) { awsjson.WriteCErr(w, awsjson.Errors(), err) }},
		{"awscbor", func(w http.ResponseWriter, _ *http.Request, err error) {
			awscbor.WriteCErr(w, awscbor.Errors(), err)
		}},
		{"awsquery", func(w http.ResponseWriter, _ *http.Request, err error) {
			awsquery.WriteQueryCErr(w, "http://sns.amazonaws.com/doc/2010-03-31/", awsquery.QueryErrors(), err)
		}},
		{"awsquery-ec2", func(w http.ResponseWriter, _ *http.Request, err error) {
			awsquery.WriteEC2CErr(w, awsquery.EC2Errors(), err)
		}},
		{"awsrestxml", func(w http.ResponseWriter, _ *http.Request, err error) {
			awsrestxml.WriteErrorResponseCErr(w, "https://route53.amazonaws.com/doc/2013-04-01/", awsrestxml.ErrorResponseErrors(), err)
		}},
		{"awsrestxml-s3", func(w http.ResponseWriter, _ *http.Request, err error) {
			awsrestxml.WriteS3CErr(w, awsrestxml.S3Errors(), err)
		}},
		{"azurearm", func(w http.ResponseWriter, _ *http.Request, err error) { azurearm.WriteCErr(w, err) }},
		{"azurearm-dataplane", func(w http.ResponseWriter, _ *http.Request, err error) {
			azurearm.WriteDataPlaneCErr(w, azurearm.DataPlaneErrors(), err)
		}},
		{"azurearm-cosmos", func(w http.ResponseWriter, _ *http.Request, err error) {
			azurearm.WriteJSONDataPlaneCErr(w, azurearm.CosmosErrors(), err)
		}},
		{"azurearm-databricks", func(w http.ResponseWriter, _ *http.Request, err error) {
			azurearm.WriteJSONDataPlaneCErr(w, azurearm.DatabricksErrors(), err)
		}},
		{"azurestorage", func(w http.ResponseWriter, _ *http.Request, err error) {
			azurestorage.WriteCErr(w, azurestorage.Errors(), err)
		}},
		{"azurestorage-table", func(w http.ResponseWriter, _ *http.Request, err error) {
			azurestorage.WriteTableCErr(w, azurestorage.Errors(), err)
		}},
		{"distribution", func(w http.ResponseWriter, _ *http.Request, err error) {
			distribution.WriteCErr(w, distribution.Errors(), err)
		}},
		{"gcprest", func(w http.ResponseWriter, _ *http.Request, err error) { gcprest.WriteCErr(w, err) }},
		{"k8sstatus", func(w http.ResponseWriter, _ *http.Request, err error) { k8sstatus.WriteError(w, err) }},
		{"gcprest-legacy", func(w http.ResponseWriter, _ *http.Request, err error) { gcprest.WriteCErr(gcprest.Legacy(w), err) }},
		{"gcsxml", func(w http.ResponseWriter, _ *http.Request, err error) { gcsxml.WriteCErr(w, err) }},
		{"grpcstatus", writeGRPCStatus},
		{"oauth2", func(w http.ResponseWriter, _ *http.Request, err error) { oauth2.WriteCErr(w, err) }},
		{"ocirest", ocirest.WriteDriverError},
		{"ocmrest", func(w http.ResponseWriter, _ *http.Request, err error) { ocmrest.WriteCErr(w, err) }},
	}

	for _, codec := range codecs {
		t.Run(codec.name, func(t *testing.T) {
			cases := make([]servetest.ErrorCase, 0, len(cerrors.Codes()))

			for _, code := range cerrors.Codes() {
				checkCodecAnswer(t, code, codec.write)

				cases = append(cases, servetest.ErrorCase{
					Section: servetest.ErrorSectionCodes,
					Name:    code.String(),
					Write: func(w http.ResponseWriter, r *http.Request) {
						codec.write(w, r, cerrors.New(code, servetest.ErrorGoldenMessage))
					},
				})
			}

			path := filepath.Join("testdata", "errors_matrix", codec.name+".golden")
			servetest.CheckErrorsGolden(t, path, *updateErrorsGolden, cases)
		})
	}
}

// writeGRPCStatus writes the gRPC status of err as text. gRPC has no HTTP
// status, so an Internal one is a 500 and any other a 400.
func writeGRPCStatus(w http.ResponseWriter, _ *http.Request, err error) {
	s := status.Convert(grpcstatus.FromError(grpcstatus.Errors(), err))

	if s.Code() == codes.Internal {
		w.WriteHeader(http.StatusInternalServerError)
	} else {
		w.WriteHeader(http.StatusBadRequest)
	}

	fmt.Fprintf(w, "grpc-code: %s\nmessage: %s\n", s.Code(), s.Message())
}

// checkCodecAnswer writes one error of code and checks that only Internal is a
// 500 and that the text holds the message without the internal code prefix.
func checkCodecAnswer(t *testing.T, code cerrors.Code, write func(w http.ResponseWriter, r *http.Request, err error)) {
	t.Helper()

	const msg = "the plain message"

	rec := httptest.NewRecorder()
	write(rec, httptest.NewRequest(http.MethodGet, "/", http.NoBody), cerrors.New(code, msg))

	if (rec.Code == http.StatusInternalServerError) != (code == cerrors.Internal) {
		t.Errorf("%s answers %d; only Internal is a 500, so give the code its own entry", code, rec.Code)
	}

	if body := rec.Body.String(); !strings.Contains(body, msg) || strings.Contains(body, code.String()+": "+msg) {
		t.Errorf("%s answers %q, want the message %q without a code prefix", code, body, msg)
	}
}
