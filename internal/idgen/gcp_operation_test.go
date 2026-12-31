package idgen

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// TestGCPOperationID: ids have GCP's shape and stay unique under a fixed
// clock, also after a restore that moved the counter.
func TestGCPOperationID(t *testing.T) {
	Reset()

	now := time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC)

	assert.Equal(t, "operation-1748779200000-00000001", GCPOperationID(now))
	assert.Equal(t, "operation-1748779200000-00000002", GCPOperationID(now))

	AdvanceTo(0x2a)
	assert.Equal(t, "operation-1748779200000-0000002b", GCPOperationID(now))
}
