package resourcegroups

import (
	"net/http"
	"strconv"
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
