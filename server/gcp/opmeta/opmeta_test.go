package opmeta_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/server/gcp/opmeta"
)

// TestPolledResponse: only a delete has a response that needs no resource.
func TestPolledResponse(t *testing.T) {
	const empty = `{"@type":"type.googleapis.com/google.protobuf.Empty"}`

	for opType, want := range map[string]string{"delete": empty, "create": "", "update": "", "restart": "", "": ""} {
		if got := string(opmeta.PolledResponse(opType)); got != want {
			t.Errorf("PolledResponse(%q) = %q, want %q", opType, got, want)
		}
	}
}
