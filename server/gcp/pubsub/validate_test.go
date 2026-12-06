package pubsub

import (
	"strings"
	"testing"
)

func TestValidatePublishLimits(t *testing.T) {
	ok := pubsubMessage{Data: "aGk="}

	many := make([]pubsubMessage, maxPublishCount+1)
	for i := range many {
		many[i] = ok
	}

	big := pubsubMessage{Data: strings.Repeat("QUJD", (maxPublishBytes/3)+10)}

	tests := []struct {
		name    string
		msgs    []pubsubMessage
		wantErr bool
	}{
		{"one message", []pubsubMessage{ok}, false},
		{"max count", many[:maxPublishCount], false},
		{"over count", many, true},
		{"over bytes", []pubsubMessage{big}, true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := validatePublish(tc.msgs) != ""; got != tc.wantErr {
				t.Fatalf("validatePublish error=%v, want %v", got, tc.wantErr)
			}
		})
	}
}
