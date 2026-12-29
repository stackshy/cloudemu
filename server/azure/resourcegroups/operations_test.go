package resourcegroups_test

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	pollhandler "github.com/stackshy/cloudemu/v2/server/azure/operations"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// recordDelete records the delete of a resource group with its outcome.
func recordDelete(t *testing.T, ops *operations.Mock, name string, failure *opdriver.Error) string {
	t.Helper()

	path := "/subscriptions/s/operationresults/" + name
	if _, err := ops.Record(opdriver.Start{
		Name: path, ResultPath: path, Kind: opdriver.KindARM, Service: "Microsoft.Resources", Parent: "s", Type: "delete", Err: failure,
	}); err != nil {
		t.Fatal(err)
	}

	return path
}

// TestOperationRecordIsBounded: the store of the delete outcomes drops the
// oldest ones and keeps the newest.
func TestOperationRecordIsBounded(t *testing.T) {
	const maxOps = 20

	clock := config.NewFakeClock(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC))
	ops := operations.New(clock, operations.Limits{Total: maxOps})

	old := recordDelete(t, ops, "old", nil)
	newest := ""

	for i := range maxOps + 5 {
		clock.Advance(time.Millisecond)
		newest = recordDelete(t, ops, "op"+strconv.Itoa(i), nil)
	}

	if _, err := ops.GetOperation(t.Context(), old); !cerrors.IsNotFound(err) {
		t.Errorf("the oldest operation: %v, want NotFound", err)
	}

	if _, err := ops.GetOperation(t.Context(), newest); err != nil {
		t.Errorf("the newest operation was dropped: %v", err)
	}

	if got, err := ops.ListOperations(t.Context(), "s", opdriver.Filter{}); err != nil || len(got) > maxOps {
		t.Errorf("%d operations recorded, %v; want at most %d", len(got), err, maxOps)
	}
}

// TestRecordedOutcomesSurviveExportImportAndUnknownPollIs404: the outcome of a
// group delete is saved state, and a poll with no record claims no success.
func TestRecordedOutcomesSurviveExportImportAndUnknownPollIs404(t *testing.T) {
	const blocked = "ResourceGroupDeletionBlocked"

	src := operations.New(config.RealClock{}, operations.Limits{})
	bad := recordDelete(t, src, "bad", &opdriver.Error{Code: cerrors.FailedPrecondition, Reason: blocked, Message: "locked"})
	good := recordDelete(t, src, "good", nil)

	seg, err := snapshottest.Take(t.Context(), src, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	dst := operations.New(config.RealClock{}, operations.Limits{})
	if err := dst.Restore(t.Context(), seg); err != nil {
		t.Fatal(err)
	}

	h := pollhandler.New(dst, nil)

	for _, tc := range []struct {
		path, body string
		code       int
	}{
		{bad, blocked, http.StatusConflict},
		{good, "", http.StatusOK},
		{"/subscriptions/s/operationresults/lost", "NotFound", http.StatusNotFound},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, http.NoBody))

		if rec.Code != tc.code || !strings.Contains(rec.Body.String(), tc.body) {
			t.Errorf("GET %s = %d %s, want %d %s", tc.path, rec.Code, rec.Body, tc.code, tc.body)
		}
	}
}
