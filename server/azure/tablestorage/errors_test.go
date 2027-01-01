package tablestorage

import (
	"context"
	"errors"
	"flag"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/data/aztables"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	tableprovider "github.com/stackshy/cloudemu/v2/providers/azure/tablestorage"
	"github.com/stackshy/cloudemu/v2/server/wire/azurestorage"
	"github.com/stackshy/cloudemu/v2/services/tablestorage/driver"
)

var updateErrorsGolden = flag.Bool("update", false, "rewrite testdata/errors.golden from what today's error writers answer")

// TestErrorsGolden pins what this package's error writers answer today:
// every cerrors code through each writer that takes an error, every reason,
// exception, sentinel or message keyword a writer tells apart, and every
// explicit (status, code) pair a handler passes to a writer. An F1 commit may
// change only the codes it names; an m-commit changes nothing.
func TestErrorsGolden(t *testing.T) {
	var cases []servetest.ErrorCase

	add := func(section, name string, write func(w http.ResponseWriter, r *http.Request)) {
		cases = append(cases, servetest.ErrorCase{Section: section, Name: name, Write: write})
	}
	codes := func(writer string, write func(w http.ResponseWriter, r *http.Request, err error)) {
		for _, code := range []cerrors.Code{
			cerrors.NotFound, cerrors.AlreadyExists, cerrors.InvalidArgument, cerrors.FailedPrecondition, cerrors.PermissionDenied,
			cerrors.Throttled, cerrors.Internal, cerrors.Unimplemented, cerrors.ResourceExhausted, cerrors.Unavailable,
			cerrors.Unauthenticated, cerrors.Aborted,
		} {
			add(servetest.ErrorSectionCodes, writer+" "+code.String(), func(w http.ResponseWriter, r *http.Request) {
				write(w, r, cerrors.New(code, servetest.ErrorGoldenMessage))
			})
		}
	}
	reason := func(name string, write func(w http.ResponseWriter, r *http.Request)) {
		add(servetest.ErrorSectionReasons, name, write)
	}
	pair := func(name string, write func(w http.ResponseWriter, r *http.Request)) {
		add(servetest.ErrorSectionPairs, name, write)
	}

	codes("writeBatchFailure", func(w http.ResponseWriter, r *http.Request, err error) { writeBatchFailure(w, err) })
	codes("writeErr", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, err) })
	reason("writeBatchFailure driver.ErrTableNotFound", func(w http.ResponseWriter, r *http.Request) { writeBatchFailure(w, driver.ErrTableNotFound) })
	reason("writeErr driver.ErrTableNotFound", func(w http.ResponseWriter, r *http.Request) { writeErr(w, driver.ErrTableNotFound) })
	pair("writeError 400 InvalidInput", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage))
	})
	pair("writeError 400 InvalidResourceName", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonInvalidResourceName, servetest.ErrorGoldenMessage))
	})
	pair("writeError 400 InvalidUri", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonInvalidURI, servetest.ErrorGoldenMessage))
	})
	pair("writeError 400 InvalidXmlDocument", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonInvalidXMLDocument, servetest.ErrorGoldenMessage))
	})
	pair("writeError 404 TableNotFound", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, azurestorage.ReasonTableNotFound, servetest.ErrorGoldenMessage))
	})
	pair("writeError 405 MethodNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, azurestorage.ReasonMethodNotAllowed, servetest.ErrorGoldenMessage))
	})
	pair("writeError 409 TableAlreadyExists", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, azurestorage.ReasonTableAlreadyExists, servetest.ErrorGoldenMessage))
	})
	pair("writeError 501 NotImplemented", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Unimplemented, servetest.ErrorGoldenMessage))
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}

func TestDeleteEntityWithoutIfMatchRejected(t *testing.T) {
	ctx := context.Background()
	tables := tableprovider.New(config.NewOptions())
	if err := tables.CreateTable(ctx, "nums"); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	if _, err := tables.InsertEntity(ctx, "nums", "p", "1", driver.Entity{"PartitionKey": "p", "RowKey": "1"}); err != nil {
		t.Fatalf("InsertEntity: %v", err)
	}

	req := httptest.NewRequest(http.MethodDelete, "/nums(PartitionKey='p',RowKey='1')", nil)
	rec := httptest.NewRecorder()
	New(tables).ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("DELETE without If-Match status = %d, want 400", rec.Code)
	}

	if !strings.Contains(rec.Body.String(), "InvalidInput") {
		t.Errorf("DELETE without If-Match body = %q, want InvalidInput", rec.Body.String())
	}

	if _, err := tables.GetEntity(ctx, "nums", "p", "1"); err != nil {
		t.Errorf("entity removed despite missing If-Match: %v", err)
	}
}

type removeIfMatchClient struct {
	next *http.Client
}

func (c removeIfMatchClient) Do(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header.Del("If-Match")

	return c.next.Do(clone)
}

// TestSDKDeleteEntityWithoutIfMatchRejected confirms the Azure Tables SDK sees
// a 400 InvalidInput response when the delete reaches the server without
// If-Match, and that the entity remains in storage.
func TestSDKDeleteEntityWithoutIfMatchRejected(t *testing.T) {
	ctx := context.Background()
	tables := tableprovider.New(config.NewOptions())

	if err := tables.CreateTable(ctx, "nums"); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	if _, err := tables.InsertEntity(
		ctx, "nums", "p", "1", driver.Entity{"PartitionKey": "p", "RowKey": "1"},
	); err != nil {
		t.Fatalf("InsertEntity: %v", err)
	}

	ts := httptest.NewServer(New(tables))
	t.Cleanup(ts.Close)

	svc, err := aztables.NewServiceClientWithNoCredential(ts.URL+"/", &aztables.ClientOptions{
		ClientOptions: policy.ClientOptions{
			Transport: removeIfMatchClient{next: ts.Client()},
			Retry:     policy.RetryOptions{MaxRetries: -1},
		},
	})
	if err != nil {
		t.Fatalf("NewServiceClientWithNoCredential: %v", err)
	}

	_, err = svc.NewClient("nums").DeleteEntity(ctx, "p", "1", nil)
	if err == nil {
		t.Fatal("SDK DeleteEntity without If-Match succeeded, want 400 InvalidInput")
	}

	var respErr *azcore.ResponseError
	if !errors.As(err, &respErr) {
		t.Fatalf("DeleteEntity error is %T, want *azcore.ResponseError: %v", err, err)
	}

	if respErr.StatusCode != http.StatusBadRequest {
		t.Errorf("DeleteEntity status = %d, want 400", respErr.StatusCode)
	}

	if respErr.ErrorCode != "InvalidInput" {
		t.Errorf("DeleteEntity code = %q, want InvalidInput", respErr.ErrorCode)
	}

	if _, err := tables.GetEntity(ctx, "nums", "p", "1"); err != nil {
		t.Errorf("entity removed despite missing If-Match: %v", err)
	}
}
