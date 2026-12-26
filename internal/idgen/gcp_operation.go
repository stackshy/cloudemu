package idgen

import (
	"fmt"
	"time"
)

// GCPOperationID returns an operation id in GCP's shape,
// "operation-<unixMilli>-<8 hex>". The hex part is the shared id counter,
// which a snapshot saves, so an id is not handed out again after a restore,
// even under a fixed clock.
func GCPOperationID(now time.Time) string {
	return GenerateID(fmt.Sprintf("operation-%d-", now.UnixMilli()))
}
