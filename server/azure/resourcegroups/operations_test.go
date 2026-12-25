package resourcegroups

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
)

func TestOperationRecordIsBounded(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC))
	h := NewWithStore(nil, nil)
	h.clock = clock

	h.recordOp("s", "old", operation{status: http.StatusOK})
	clock.Advance(opMaxAge + time.Minute)
	h.recordOp("s", "new", operation{status: http.StatusOK})

	if _, ok := h.lookupOp("s", "old"); ok {
		t.Error("an operation older than the retention is still recorded")
	}

	if _, ok := h.lookupOp("s", "new"); !ok {
		t.Error("the fresh operation was dropped")
	}

	for i := range maxOps + 50 {
		clock.Advance(time.Millisecond)
		h.recordOp("s", "op"+strconv.Itoa(i), operation{status: http.StatusOK})
	}

	if len(h.ops) > maxOps {
		t.Errorf("%d operations recorded, want at most %d", len(h.ops), maxOps)
	}

	if _, ok := h.lookupOp("s", "op"+strconv.Itoa(maxOps+49)); !ok {
		t.Error("the newest operation was dropped")
	}
}

func TestRecordedOutcomesSurviveExportImportAndUnknownPollIs404(t *testing.T) {
	src := NewWithStore(nil, nil)
	src.recordOp("s", "bad", operation{status: http.StatusOK, code: codeDeletionBlocked, message: "locked"})
	src.recordOp("s", "good", operation{status: http.StatusOK})

	raw, err := src.ExportState(true)
	if err != nil {
		t.Fatal(err)
	}

	dst := NewWithStore(nil, nil)
	if err = dst.ImportState(raw); err != nil {
		t.Fatal(err)
	}

	poll := func(id string) (int, string) {
		rec := httptest.NewRecorder()
		dst.pollOperation(rec, "s", id)

		return rec.Code, rec.Body.String()
	}

	if code, body := poll("bad"); code != http.StatusConflict || !strings.Contains(body, codeDeletionBlocked) {
		t.Errorf("failed delete after import = %d %s, want 409 %s", code, body, codeDeletionBlocked)
	}

	if code, _ := poll("good"); code != http.StatusOK {
		t.Errorf("successful delete after import = %d, want 200", code)
	}

	if code, _ := poll("lost"); code != http.StatusNotFound {
		t.Errorf("poll of an operation with no record = %d, want 404, not a claimed success", code)
	}
}
