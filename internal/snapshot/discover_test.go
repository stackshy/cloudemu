package snapshot_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// fakeService is a minimal Snapshottable.
type fakeService struct{ name string }

func (f *fakeService) Snapshot(context.Context, bool) (json.RawMessage, error) {
	return json.RawMessage(`"` + f.name + `"`), nil
}

func (f *fakeService) Restore(context.Context, json.RawMessage) error { return nil }

// keysOf returns the sorted keys Discover finds in p.
func keysOf(p any) []string {
	return slices.Sorted(func(yield func(string) bool) {
		for k := range snapshot.Discover(p) {
			if !yield(k) {
				return
			}
		}
	})
}

// discoverStrict reports the error Discover gives for p. Today's Discover
// has no error result, so every provider struct is accepted.
func discoverStrict(p any) error {
	_ = snapshot.Discover(p)

	return nil
}

// TestFieldRenameKeepsSnapshotKey renames a service field: its key comes from
// the tag, so an older snapshot still restores into it.
func TestFieldRenameKeepsSnapshotKey(t *testing.T) {
	p := &struct {
		SQSRenamed *fakeService `snapshot:"sqs"`
	}{SQSRenamed: &fakeService{name: "sqs"}}

	gap := &servetest.Gap{Issues: []string{"B6"}, Symptom: "key sqsrenamed, want sqs"}

	servetest.Expect(t, gap, "rename", func() error {
		if got := keysOf(p); !slices.Equal(got, []string{"sqs"}) {
			return errors.New("key " + strings.Join(got, ",") + ", want sqs")
		}

		return nil
	})
}

// TestTwoInstancesOfOneTypeKeepTheirKeys keeps two fields of one service type
// apart, as Azure Service Bus and Queue Storage are.
func TestTwoInstancesOfOneTypeKeepTheirKeys(t *testing.T) {
	p := &struct {
		Bus    *fakeService `snapshot:"servicebus"`
		Queues *fakeService `snapshot:"queues"`
	}{Bus: &fakeService{name: "bus"}, Queues: &fakeService{name: "queues"}}

	gap := &servetest.Gap{Issues: []string{"B6"}, Symptom: "key"}

	servetest.Expect(t, gap, "two-instances", func() error {
		if got := keysOf(p); !slices.Equal(got, []string{"queues", "servicebus"}) {
			return errors.New("key " + strings.Join(got, ",") + ", want queues,servicebus")
		}

		return nil
	})
}

// TestDiscoverRejectsUntaggedService refuses a service field with no tag, so
// a new service cannot be saved under a name nobody chose.
func TestDiscoverRejectsUntaggedService(t *testing.T) {
	p := &struct {
		S3 *fakeService
	}{S3: &fakeService{name: "s3"}}

	gap := &servetest.Gap{Issues: []string{"B6"}, Symptom: "accepted untagged field"}

	servetest.Expect(t, gap, "untagged", func() error {
		if discoverStrict(p) == nil {
			return errors.New("accepted untagged field S3")
		}

		return nil
	})
}
