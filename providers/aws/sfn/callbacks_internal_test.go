package sfn

import (
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/aws/sfn/asl"
)

func newInternalMock() (*Mock, *config.FakeClock) {
	clock := config.NewFakeClock(time.Unix(1000, 0))

	return New(config.NewOptions(config.WithClock(clock), config.WithRegion("us-east-1"), config.WithAccountID("000000000000"))), clock
}

// Closed tokens are remembered only for closedTokenTTL and never beyond the cap.
func TestClosedTokenLedgerIsBounded(t *testing.T) {
	m, clock := newInternalMock()

	for i := 0; i < maxClosedTokens+50; i++ {
		m.closeToken(callbackIDPrefix+string(rune('a'+i%26))+time.Duration(i).String(), "exec")
	}

	if n := len(m.closedTokens); n > maxClosedTokens {
		t.Fatalf("ledger holds %d tokens, cap is %d", n, maxClosedTokens)
	}

	// Past the TTL, the next overflow sweeps the expired entries out.
	clock.Advance(closedTokenTTL + time.Hour)

	for i := 0; i < maxClosedTokens+1-len(m.closedTokens)+1; i++ {
		m.closeToken("fresh"+time.Duration(i).String(), "exec")
	}

	if n := len(m.closedTokens); n >= maxClosedTokens {
		t.Fatalf("expired tokens not pruned: %d entries", n)
	}
}

// A task closed by timeout or stop leaves the activity's poll queue.
func TestClosedActivityTaskLeavesQueue(t *testing.T) {
	m, _ := newInternalMock()

	arn := "arn:aws:states:us-east-1:000000000000:activity:q"
	task := m.newPending(asl.CallbackSpec{ExecArn: "e", ActivityArn: arn, Input: "{}"})

	m.tasksMu.RLock()
	queued := len(m.runs.tasks.queued[arn])
	m.tasksMu.RUnlock()

	if queued != 1 {
		t.Fatalf("queued = %d, want 1", queued)
	}

	m.closeToken(task.Token(), "e")

	m.tasksMu.RLock()
	defer m.tasksMu.RUnlock()

	if _, ok := m.runs.tasks.queued[arn]; ok {
		t.Fatalf("closed task still queued: %v", m.runs.tasks.queued[arn])
	}
}
