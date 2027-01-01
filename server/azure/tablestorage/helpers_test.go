package tablestorage

import (
	"strings"
	"testing"
)

func TestNestedOverflowErrorPathFormattedOnce(t *testing.T) {
	payload := `{"PartitionKey":"org","RowKey":"deep","x":`
	for range 64 {
		payload += `{"nested":[`
	}

	payload += `1e309`

	for range 64 {
		payload += `]}`
	}

	payload += `}`

	if _, err := decodeEntityJSON([]byte(payload)); err == nil {
		t.Fatal("deep nested overflow unexpectedly accepted")
	} else if got := strings.Count(err.Error(), `property "x"`); got != 1 {
		t.Fatalf("overflow error repeated property prefix %d times: %s", got, err)
	}
}
