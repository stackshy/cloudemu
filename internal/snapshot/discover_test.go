package snapshot_test

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// fakeService is a minimal Snapshottable.
type fakeService struct{ name string }

func (f *fakeService) Snapshot(context.Context, bool) (json.RawMessage, error) {
	return json.RawMessage(`"` + f.name + `"`), nil
}

func (f *fakeService) Restore(context.Context, json.RawMessage) error { return nil }

// notService holds state but cannot snapshot itself.
type notService struct{}

// discoverKeys returns the sorted global and regional keys of p.
func discoverKeys(t *testing.T, p any) (global, regional []string) {
	t.Helper()

	g, r, err := snapshot.Discover(p)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}

	return slices.Sorted(maps.Keys(g)), slices.Sorted(maps.Keys(r))
}

// discoverErr returns the error Discover gives for p, failing when it accepts p.
func discoverErr(t *testing.T, p any) string {
	t.Helper()

	g, r, err := snapshot.Discover(p)
	if err == nil {
		t.Fatalf("Discover accepted %T: global %v, regional %v", p, slices.Sorted(maps.Keys(g)), slices.Sorted(maps.Keys(r)))
	}

	return err.Error()
}

// TestFieldRenameKeepsSnapshotKey renames a service field: its key comes from
// the tag, so an older snapshot still restores into it.
func TestFieldRenameKeepsSnapshotKey(t *testing.T) {
	p := &struct {
		SQSRenamed *fakeService `snapshot:"sqs"`
	}{SQSRenamed: &fakeService{name: "sqs"}}

	if _, got := discoverKeys(t, p); !slices.Equal(got, []string{"sqs"}) {
		t.Fatalf("key %s, want sqs", strings.Join(got, ","))
	}
}

// TestTwoInstancesOfOneTypeKeepTheirKeys keeps two fields of one service type
// apart, as Azure Service Bus and Queue Storage are, and splits out the
// services tagged global.
func TestTwoInstancesOfOneTypeKeepTheirKeys(t *testing.T) {
	bus, queues, iam := &fakeService{name: "bus"}, &fakeService{name: "queues"}, &fakeService{name: "iam"}
	p := &struct {
		Bus    *fakeService `snapshot:"servicebus"`
		Queues *fakeService `snapshot:"queues"`
		IAM    *fakeService `snapshot:"iam,global"`
	}{Bus: bus, Queues: queues, IAM: iam}

	global, regional, err := snapshot.Discover(p)
	if err != nil {
		t.Fatal(err)
	}

	if global["iam"] != iam || len(global) != 1 {
		t.Fatalf("global keys %v, want iam", slices.Sorted(maps.Keys(global)))
	}

	if regional["servicebus"] != bus || regional["queues"] != queues || len(regional) != 2 {
		t.Fatalf("regional keys %v, want queues,servicebus on their own instances", slices.Sorted(maps.Keys(regional)))
	}
}

// TestDiscoverRejectsUntaggedService refuses a service field with no tag, so
// a new service cannot be saved under a name nobody chose.
func TestDiscoverRejectsUntaggedService(t *testing.T) {
	for name, p := range map[string]any{
		"set":   &struct{ S3 *fakeService }{S3: &fakeService{name: "s3"}},
		"nil":   &struct{ S3 *fakeService }{},
		"iface": &struct{ S3 any }{S3: &fakeService{name: "s3"}},
	} {
		if msg := discoverErr(t, p); !strings.Contains(msg, "S3 is Snapshottable but has no snapshot tag") {
			t.Errorf("%s: error %q, want the untagged field named", name, msg)
		}
	}

	// A field that is not a service needs no tag.
	if g, r := discoverKeys(t, &struct {
		Region string
		Engine *notService
		Later  any
	}{Region: "eu-west-1", Engine: &notService{}}); len(g)+len(r) != 0 {
		t.Fatalf("keys %v %v for a struct with no services", g, r)
	}
}

// TestDiscoverRejectsNilOrNonSnapshottableTaggedField refuses a tagged field
// that would be skipped on save, so its data is never silently missing.
func TestDiscoverRejectsNilOrNonSnapshottableTaggedField(t *testing.T) {
	var typedNil *fakeService

	for name, p := range map[string]any{
		"nil pointer": &struct {
			S3 *fakeService `snapshot:"s3"`
		}{},
		"nil interface": &struct {
			S3 any `snapshot:"s3"`
		}{},
		"nil inside iface": &struct {
			S3 any `snapshot:"s3"`
		}{S3: typedNil},
		"not a service": &struct {
			S3 *notService `snapshot:"s3"`
		}{S3: &notService{}},
		"iface not a service": &struct {
			S3 any `snapshot:"s3"`
		}{S3: &notService{}},
	} {
		if msg := discoverErr(t, p); !strings.Contains(msg, `S3 is tagged "s3" but is nil or not Snapshottable`) {
			t.Errorf("%s: error %q", name, msg)
		}
	}

	for name, p := range map[string]any{
		"empty key": &struct {
			S3 *fakeService `snapshot:""`
		}{S3: &fakeService{}},
		"unknown option": &struct {
			S3 *fakeService `snapshot:"s3,regional"`
		}{S3: &fakeService{}},
	} {
		if msg := discoverErr(t, p); !strings.Contains(msg, "S3") {
			t.Errorf("%s: error %q does not name the field", name, msg)
		}
	}
}

// TestDiscoverRejectsDuplicateKey refuses two fields with one key, which would
// otherwise save one of them and drop the other.
func TestDiscoverRejectsDuplicateKey(t *testing.T) {
	p := &struct {
		Route53 *fakeService `snapshot:"route53"`
		DNS     *fakeService `snapshot:"route53,global"`
	}{Route53: &fakeService{}, DNS: &fakeService{}}

	if msg := discoverErr(t, p); !strings.Contains(msg, `Route53 and`) || !strings.Contains(msg, `DNS share the key "route53"`) {
		t.Fatalf("error %q, want both fields and the key", msg)
	}
}

// TestDiscoverRejectsNonStruct refuses anything but a provider struct.
func TestDiscoverRejectsNonStruct(t *testing.T) {
	var nilProvider *struct{}

	for name, p := range map[string]any{"nil pointer": nilProvider, "map": map[string]int{}} {
		if _, _, err := snapshot.Discover(p); err == nil {
			t.Errorf("%s: Discover accepted it", name)
		}
	}
}
