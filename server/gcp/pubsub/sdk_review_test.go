package pubsub_test

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/api/option"
	pubsubv1 "google.golang.org/api/pubsub/v1"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// Topic retention longer than the subscription's replays messages older than
// the subscription retention.
func TestSDKPubSubTopicRetentionOutlivesSubscription(t *testing.T) {
	svc, clock := newClockedService(t)
	start := clock.Now()

	if _, err := svc.Projects.Topics.Create(retTopic, &pubsubv1.Topic{MessageRetentionDuration: "2678400s"}).Do(); err != nil {
		t.Fatalf("create topic: %v", err)
	}

	mustSub(t, svc, retSub, &pubsubv1.Subscription{Topic: retTopic, MessageRetentionDuration: "600s"})
	publish(t, svc, retTopic, text("one"))
	ack(t, svc, retSub, wantData(t, svc, retSub, "one"))
	clock.Advance(time.Hour)
	seekTime(t, svc, retSub, start)
	wantData(t, svc, retSub, "one")
}

// A seek replays a dead lettered message with a fresh attempt count.
func TestSDKPubSubSeekReplaysDeadLettered(t *testing.T) {
	for _, mode := range []string{"time", "snapshot"} {
		t.Run(mode, func(t *testing.T) {
			svc, clock := newClockedService(t)
			start := clock.Now()
			dlq := retTopic + "-dlq"

			mustTopic(t, svc, dlq)
			mustTopic(t, svc, retTopic)
			mustSub(t, svc, retSub, &pubsubv1.Subscription{
				Topic: retTopic, RetainAckedMessages: true,
				DeadLetterPolicy: &pubsubv1.DeadLetterPolicy{DeadLetterTopic: dlq},
			})
			publish(t, svc, retTopic, text("poison"))

			snap := "projects/demo/snapshots/before"
			if _, err := svc.Projects.Snapshots.Create(snap, &pubsubv1.CreateSnapshotRequest{Subscription: retSub}).Do(); err != nil {
				t.Fatalf("snapshot: %v", err)
			}

			for range 5 {
				nackAll(t, svc, retSub, wantData(t, svc, retSub, "poison"))
			}

			wantData(t, svc, retSub, "")

			if mode == "time" {
				seekTime(t, svc, retSub, start)
			} else if _, err := svc.Projects.Subscriptions.Seek(retSub, &pubsubv1.SeekRequest{Snapshot: snap}).Do(); err != nil {
				t.Fatalf("seek: %v", err)
			}

			got := pull(t, svc, retSub, 10).ReceivedMessages
			if len(got) != 1 || got[0].DeliveryAttempt != 1 {
				t.Fatalf("after seek = %+v, want the message with attempt 1", got)
			}
		})
	}
}

// The forward happens when the last attempt fails, even if the source
// subscription is never pulled again, and pushes to the dead letter topic.
func TestSDKPubSubDeadLetterForwardedOnFailure(t *testing.T) {
	for _, mode := range []string{"nack", "expiry"} {
		t.Run(mode, func(t *testing.T) {
			svc, clock := newClockedService(t)
			dlq, dlqSub, pushSub := retTopic+"-dlq", retSub+"-dlq", retSub+"-push"
			pushed := make(chan struct{}, 1)
			ts := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { pushed <- struct{}{} }))
			t.Cleanup(ts.Close)

			mustTopic(t, svc, dlq)
			mustTopic(t, svc, retTopic)
			mustSub(t, svc, dlqSub, &pubsubv1.Subscription{Topic: dlq})
			mustSub(t, svc, pushSub, &pubsubv1.Subscription{Topic: dlq, PushConfig: &pubsubv1.PushConfig{PushEndpoint: ts.URL}})
			mustSub(t, svc, retSub, &pubsubv1.Subscription{
				Topic: retTopic, DeadLetterPolicy: &pubsubv1.DeadLetterPolicy{DeadLetterTopic: dlq},
			})
			publish(t, svc, retTopic, text("poison"))

			for range 4 {
				nackAll(t, svc, retSub, wantData(t, svc, retSub, "poison"))
			}

			last := wantData(t, svc, retSub, "poison")
			if mode == "nack" {
				nackAll(t, svc, retSub, last)

				select {
				case <-pushed:
				case <-time.After(5 * time.Second):
					t.Fatal("dead letter was not pushed on the final nack")
				}
			} else {
				clock.Advance(11 * time.Second)
			}

			wantData(t, svc, dlqSub, "poison")
		})
	}
}

// Nested records of zero-width types cost exponential work for no input.
func TestSDKPubSubAvroWorkBudget(t *testing.T) {
	svc := newSDKService(t)
	def := `{"type":"record","name":"L0","fields":[{"name":"n","type":"null"}]}`

	for i := 1; i <= 27; i++ {
		prev := "L" + strconv.Itoa(i-1)
		def = `{"type":"record","name":"L` + strconv.Itoa(i) + `","fields":[{"name":"a","type":` + def +
			`},{"name":"b","type":"` + prev + `"}]}`
	}

	createAvroTopic(t, svc, def, "BINARY")

	start := time.Now()
	bombs := make([]*pubsubv1.PubsubMessage, 1000)
	for i := range bombs {
		bombs[i] = &pubsubv1.PubsubMessage{Attributes: map[string]string{"k": "v"}}
	}

	_, err := svc.Projects.Topics.Publish(retTopic, &pubsubv1.PublishRequest{Messages: bombs}).Do()
	requireStatus(t, err, http.StatusBadRequest, "over budget")

	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("publish took %s", d)
	}
}

func TestSDKPubSubAvroNamespacedUnion(t *testing.T) {
	svc := newSDKService(t)

	createAvroTopic(t, svc, `{"type":"record","name":"R","namespace":"com.ex","fields":[{"name":"u","type":[`+
		`"null",{"type":"record","name":"Foo","fields":[{"name":"x","type":"int"}]},"string"]},`+
		`{"name":"v","type":["null","Foo","com.ex.Foo"]}]}`, "JSON")

	publish(t, svc, retTopic, text(`{"u":{"com.ex.Foo":{"x":1}},"v":null}`))
	publish(t, svc, retTopic, text(`{"u":{"string":"s"},"v":{"com.ex.Foo":{"x":1}}}`))

	_, err := svc.Projects.Topics.Publish(retTopic,
		&pubsubv1.PublishRequest{Messages: []*pubsubv1.PubsubMessage{text(`{"u":{"Foo":{"x":1}},"v":null}`)}}).Do()
	requireStatus(t, err, http.StatusBadRequest, "short union branch name")
}

func TestSDKPubSubSchemaRevisionPins(t *testing.T) {
	svc := newSDKService(t)
	name := "projects/demo/schemas/pinned"
	body := &pubsubv1.Schema{Type: "AVRO", Definition: `"string"`}

	rev, err := svc.Projects.Schemas.Create("projects/demo", body).SchemaId("pinned").Do()
	if err != nil {
		t.Fatalf("create schema: %v", err)
	}

	for _, s := range []*pubsubv1.SchemaSettings{
		{Schema: name, FirstRevisionId: "nope"}, {Schema: name, LastRevisionId: "nope"},
	} {
		_, err = svc.Projects.Topics.Create(retTopic, &pubsubv1.Topic{SchemaSettings: s}).Do()
		requireStatus(t, err, http.StatusNotFound, "unknown revision")
	}

	if _, err = svc.Projects.Topics.Create(retTopic, &pubsubv1.Topic{SchemaSettings: &pubsubv1.SchemaSettings{
		Schema: name, Encoding: "JSON", FirstRevisionId: rev.RevisionId, LastRevisionId: rev.RevisionId,
	}}).Do(); err != nil {
		t.Fatalf("create topic: %v", err)
	}

	if _, err = svc.Projects.Schemas.Commit(name, &pubsubv1.CommitSchemaRequest{
		Schema: &pubsubv1.Schema{Name: name, Type: "AVRO", Definition: `"int"`},
	}).Do(); err != nil {
		t.Fatalf("commit: %v", err)
	}

	if _, err = svc.Projects.Schemas.DeleteRevision(name).RevisionId(rev.RevisionId).Do(); err != nil {
		t.Fatalf("delete revision: %v", err)
	}

	_, err = svc.Projects.Topics.Publish(retTopic,
		&pubsubv1.PublishRequest{Messages: []*pubsubv1.PubsubMessage{text(`"s"`)}}).Do()
	requireStatus(t, err, http.StatusBadRequest, "publish with a deleted pinned revision")
}

// Without topic retention a message published before any subscription is gone.
func TestSDKPubSubNoSubscriptionDiscards(t *testing.T) {
	svc := newSDKService(t)

	mustTopic(t, svc, retTopic)
	publish(t, svc, retTopic, text("lost"))
	mustSub(t, svc, retSub, &pubsubv1.Subscription{Topic: retTopic})

	if res := pull(t, svc, retSub, 1); len(res.ReceivedMessages) != 0 {
		t.Fatalf("pull = %+v; want nothing", res)
	}
}

// Attributes and ordering keys count against the 10MB publish request limit.
func TestSDKPubSubRequestSizeCountsAttributes(t *testing.T) {
	svc := newSDKService(t)
	mustTopic(t, svc, retTopic)

	_, err := svc.Projects.Topics.Publish(retTopic, &pubsubv1.PublishRequest{Messages: []*pubsubv1.PubsubMessage{{
		Data:       base64.StdEncoding.EncodeToString(make([]byte, 10<<20-100)),
		Attributes: map[string]string{"k": strings.Repeat("v", 200)},
	}}}).Do()
	requireStatus(t, err, http.StatusBadRequest, "data plus attributes over 10MB")
}

func createAvroTopic(t *testing.T, svc *pubsubv1.Service, def, encoding string) {
	t.Helper()

	if _, err := svc.Projects.Schemas.Create("projects/demo",
		&pubsubv1.Schema{Type: "AVRO", Definition: def}).SchemaId("avro").Do(); err != nil {
		t.Fatalf("create schema: %v", err)
	}

	if _, err := svc.Projects.Topics.Create(retTopic, &pubsubv1.Topic{SchemaSettings: &pubsubv1.SchemaSettings{
		Schema: "projects/demo/schemas/avro", Encoding: encoding,
	}}).Do(); err != nil {
		t.Fatalf("create topic: %v", err)
	}
}

// A missing dead letter topic keeps the message on the source subscription.
func TestSDKPubSubDeadLetterTopicDeleted(t *testing.T) {
	svc := newSDKService(t)
	dlq := retTopic + "-dlq"

	mustTopic(t, svc, dlq)
	mustTopic(t, svc, retTopic)
	mustSub(t, svc, retSub, &pubsubv1.Subscription{
		Topic: retTopic, DeadLetterPolicy: &pubsubv1.DeadLetterPolicy{DeadLetterTopic: dlq},
	})
	publish(t, svc, retTopic, text("poison"))

	if _, err := svc.Projects.Topics.Delete(dlq).Do(); err != nil {
		t.Fatalf("delete: %v", err)
	}

	for range 7 {
		nackAll(t, svc, retSub, wantData(t, svc, retSub, "poison"))
	}

	// Once the topic is back the spent message is forwarded.
	mustTopic(t, svc, dlq)
	mustSub(t, svc, retSub+"-dlq", &pubsubv1.Subscription{Topic: dlq})
	wantData(t, svc, retSub, "")
	wantData(t, svc, retSub+"-dlq", "poison")
}

// intArray is the Avro binary encoding of one block of n small ints.
func intArray(n int) []byte {
	out := binary.AppendVarint(nil, int64(n))
	for range n {
		out = append(out, 2)
	}

	return append(out, 0)
}

func TestSDKPubSubAvroLargeValidBinary(t *testing.T) {
	tests := []struct {
		name, fields string
		items        int
	}{
		{"3MB of one int records", `{"name":"x","type":"int"}`, 3 << 20},
		{"9MB of one int records", `{"name":"x","type":"int"}`, 9 << 20},
		{"records with null fields", `{"name":"a","type":"null"},{"name":"b","type":"null"},` +
			`{"name":"c","type":"null"},{"name":"d","type":"null"},{"name":"x","type":"int"}`, 100_000},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc := newSDKService(t)
			createAvroTopic(t, svc, `{"type":"array","items":{"type":"record","name":"R","fields":[`+tc.fields+`]}}`, "BINARY")

			data := intArray(tc.items)
			publish(t, svc, retTopic, &pubsubv1.PubsubMessage{Data: base64.StdEncoding.EncodeToString(data)})

			// A truncated block is still rejected.
			_, err := svc.Projects.Topics.Publish(retTopic, &pubsubv1.PublishRequest{Messages: []*pubsubv1.PubsubMessage{
				{Data: base64.StdEncoding.EncodeToString(data[:len(data)/2])},
			}}).Do()
			requireStatus(t, err, http.StatusBadRequest, "truncated")
		})
	}
}

// The serve scheduler's Tick forwards a lapsed last attempt with no pull.
func TestSDKPubSubDeadLetterTick(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"), config.WithClock(clock))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{PubSub: cloud.PubSub}))
	t.Cleanup(ts.Close)

	svc, err := pubsubv1.NewService(context.Background(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	dlq := retTopic + "-dlq"
	pushed := make(chan struct{}, 1)
	sink := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { pushed <- struct{}{} }))
	t.Cleanup(sink.Close)

	mustTopic(t, svc, dlq)
	mustTopic(t, svc, retTopic)
	mustSub(t, svc, retSub+"-push", &pubsubv1.Subscription{Topic: dlq, PushConfig: &pubsubv1.PushConfig{PushEndpoint: sink.URL}})
	mustSub(t, svc, retSub, &pubsubv1.Subscription{
		Topic: retTopic, DeadLetterPolicy: &pubsubv1.DeadLetterPolicy{DeadLetterTopic: dlq},
	})
	publish(t, svc, retTopic, text("poison"))

	for range 4 {
		nackAll(t, svc, retSub, wantData(t, svc, retSub, "poison"))
	}

	wantData(t, svc, retSub, "poison")

	if cloud.PubSub.Tick(context.Background(), clock.Now()) {
		t.Fatal("tick reported a change before the deadline")
	}

	clock.Advance(11 * time.Second)

	if !cloud.PubSub.Tick(context.Background(), clock.Now()) {
		t.Fatal("tick did not forward the lapsed message")
	}

	select {
	case <-pushed:
	case <-time.After(5 * time.Second):
		t.Fatal("the forwarded message was not pushed")
	}
}

// Deleting the revision a topic's range starts or ends with moves that end to
// the nearest revision still in the range. The range survives a restore, and
// publishing fails only once every revision in it is gone.
func TestSDKPubSubDeletedRevisionNarrowsRange(t *testing.T) {
	const (
		name  = "projects/p-a/schemas/ranged"
		topic = "projects/p-a/topics/ranged"
	)

	cloud := cloudemu.NewGCP(config.WithGCPProjects("p-a", "p-b"))
	svc := sdkServiceFor(t, cloud)

	commit := func(def string) string {
		rev, err := svc.Projects.Schemas.Commit(name, &pubsubv1.CommitSchemaRequest{
			Schema: &pubsubv1.Schema{Name: name, Type: "AVRO", Definition: def},
		}).Do()
		if err != nil {
			t.Fatalf("commit %s: %v", def, err)
		}

		return rev.RevisionId
	}
	remove := func(rev string) {
		if _, err := svc.Projects.Schemas.DeleteRevision(name).RevisionId(rev).Do(); err != nil {
			t.Fatalf("delete revision: %v", err)
		}
	}
	send := func(data string) error {
		_, err := svc.Projects.Topics.Publish(topic,
			&pubsubv1.PublishRequest{Messages: []*pubsubv1.PubsubMessage{text(data)}}).Do()

		return err
	}
	settings := func(first, last string) *pubsubv1.SchemaSettings {
		return &pubsubv1.SchemaSettings{Schema: name, Encoding: "JSON", FirstRevisionId: first, LastRevisionId: last}
	}

	created, err := svc.Projects.Schemas.Create("projects/p-a",
		&pubsubv1.Schema{Type: "AVRO", Definition: `"string"`}).SchemaId("ranged").Do()
	if err != nil {
		t.Fatalf("create schema: %v", err)
	}

	first, middle, last := created.RevisionId, commit(`"int"`), commit(`"boolean"`)

	if _, err = svc.Projects.Topics.Create(topic, &pubsubv1.Topic{SchemaSettings: settings(first, last)}).Do(); err != nil {
		t.Fatalf("create topic: %v", err)
	}

	remove(first)

	for _, valid := range []string{`1`, `true`} {
		if err = send(valid); err != nil {
			t.Fatalf("publish %s after deleting the first revision: %v", valid, err)
		}
	}

	requireStatus(t, send(`"s"`), http.StatusBadRequest, "message of the deleted first revision")
	remove(last)
	commit(`"string"`)

	state, err := snapshottest.Take(context.Background(), cloud.PubSub, snapshot.Options{})
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	if err = cloud.PubSub.Restore(context.Background(), state); err != nil {
		t.Fatalf("import: %v", err)
	}

	if err = send(`1`); err != nil {
		t.Fatalf("publish after deleting the last revision: %v", err)
	}

	requireStatus(t, send(`true`), http.StatusBadRequest, "message of the deleted last revision")
	requireStatus(t, send(`"s"`), http.StatusBadRequest, "message of a revision after the range")
	remove(middle)
	requireStatus(t, send(`1`), http.StatusBadRequest, "publish with no revision left in the range")

	_, err = svc.Projects.Topics.Create(topic+"-two", &pubsubv1.Topic{SchemaSettings: settings(first, "")}).Do()
	requireStatus(t, err, http.StatusNotFound, "new topic naming a deleted revision")
}

// TestSDKPubSubDeleteRevisionByName guards the documented schema@revisionId
// name form, and that the deprecated revisionId parameter still works.
func TestSDKPubSubDeleteRevisionByName(t *testing.T) {
	const name = "projects/demo/schemas/by-name"

	svc := newSDKService(t)

	created, err := svc.Projects.Schemas.Create("projects/demo",
		&pubsubv1.Schema{Type: "AVRO", Definition: `"string"`}).SchemaId("by-name").Do()
	if err != nil {
		t.Fatalf("create schema: %v", err)
	}

	revs := []string{created.RevisionId}

	for _, def := range []string{`"int"`, `"long"`} {
		rev, cerr := svc.Projects.Schemas.Commit(name, &pubsubv1.CommitSchemaRequest{
			Schema: &pubsubv1.Schema{Name: name, Type: "AVRO", Definition: def},
		}).Do()
		if cerr != nil {
			t.Fatalf("commit %s: %v", def, cerr)
		}

		revs = append(revs, rev.RevisionId)
	}

	_, err = svc.Projects.Schemas.DeleteRevision(name).Do()
	requireStatus(t, err, http.StatusBadRequest, "delete without a revision id")

	_, err = svc.Projects.Schemas.DeleteRevision(name + "@nope").Do()
	requireStatus(t, err, http.StatusNotFound, "delete an unknown revision")

	got, err := svc.Projects.Schemas.DeleteRevision(name + "@" + revs[0]).Do()
	if err != nil {
		t.Fatalf("delete %s@%s: %v", name, revs[0], err)
	}

	if got.Name != name {
		t.Errorf("response name = %q, want %q", got.Name, name)
	}

	if got.RevisionId != created.RevisionId || got.Definition != created.Definition {
		t.Errorf("deleted revision = %s %q, want %s %q", got.RevisionId, got.Definition, created.RevisionId, created.Definition)
	}

	_, err = svc.Projects.Schemas.Get(name + "@" + revs[0]).Do()
	requireStatus(t, err, http.StatusNotFound, "get the deleted revision")

	// The revision in the name wins over the deprecated parameter.
	if _, err = svc.Projects.Schemas.DeleteRevision(name + "@" + revs[1]).RevisionId(revs[2]).Do(); err != nil {
		t.Fatalf("delete with both forms: %v", err)
	}

	left, err := svc.Projects.Schemas.ListRevisions(name).Do()
	if err != nil || len(left.Schemas) != 1 || left.Schemas[0].RevisionId != revs[2] {
		t.Fatalf("remaining revisions = %+v, %v; want only %s", left, err, revs[2])
	}

	_, err = svc.Projects.Schemas.DeleteRevision(name + "@" + revs[2]).Do()
	requireStatus(t, err, http.StatusBadRequest, "delete the only revision")
}

// A rollback must name the revision to roll back to; without one nothing is
// committed.
func TestSDKPubSubRollbackRequiresRevision(t *testing.T) {
	svc := newSDKService(t)

	const name = "projects/demo/schemas/rolled"

	first, err := svc.Projects.Schemas.Create("projects/demo",
		&pubsubv1.Schema{Type: "AVRO", Definition: `{"type":"string"}`}).SchemaId("rolled").Do()
	if err != nil {
		t.Fatalf("create schema: %v", err)
	}

	_, err = svc.Projects.Schemas.Rollback(name, &pubsubv1.RollbackSchemaRequest{}).Do()
	requireStatus(t, err, http.StatusBadRequest, "rollback without revisionId")

	if !strings.Contains(err.Error(), "revisionId") {
		t.Errorf("rollback error %v does not name revisionId", err)
	}

	_, err = svc.Projects.Schemas.Rollback(name, &pubsubv1.RollbackSchemaRequest{RevisionId: "00000000"}).Do()
	requireStatus(t, err, http.StatusNotFound, "rollback to an unknown revision")

	if revs, lErr := svc.Projects.Schemas.ListRevisions(name).Do(); lErr != nil || len(revs.Schemas) != 1 {
		t.Fatalf("revisions after rejected rollbacks = %+v, %v; want 1", revs, lErr)
	}

	got, err := svc.Projects.Schemas.Rollback(name, &pubsubv1.RollbackSchemaRequest{RevisionId: first.RevisionId}).Do()
	if err != nil || got.RevisionId == first.RevisionId || got.Definition != first.Definition {
		t.Fatalf("rollback = %+v, %v; want a new revision of the same definition", got, err)
	}
}

// TestSDKPubSubDeleteRevisionRecordedName guards the recorded operation name of
// deleteRevision, which faults and metrics are keyed by.
func TestSDKPubSubDeleteRevisionRecordedName(t *testing.T) {
	inj := inject.NewInjector()
	inj.Set(inject.Rule{Operation: "DeleteSchemaRevision"},
		cerrors.New(cerrors.PermissionDenied, "injected fault"), inject.Always{})

	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"), config.WithInterceptors(inj))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{PubSub: cloud.PubSub}))
	t.Cleanup(ts.Close)

	svc, err := pubsubv1.NewService(context.Background(),
		option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	_, err = svc.Projects.Schemas.DeleteRevision("projects/demo/schemas/s@c7cfa2a8").Do()
	requireStatus(t, err, http.StatusForbidden, "injected fault on DeleteSchemaRevision")
}

// deleteRevision is one driver call, so a failing read does not change the
// answer: it is the deleted revision.
func TestSDKPubSubDeleteRevisionAfterMissedRead(t *testing.T) {
	inj := inject.NewInjector()

	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"), config.WithInterceptors(inj))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{PubSub: cloud.PubSub}))
	t.Cleanup(ts.Close)

	svc, err := pubsubv1.NewService(context.Background(),
		option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	const name = "projects/demo/schemas/missed"

	first, err := svc.Projects.Schemas.Create("projects/demo",
		&pubsubv1.Schema{Type: "AVRO", Definition: `{"type":"string"}`}).SchemaId("missed").Do()
	if err != nil {
		t.Fatalf("create schema: %v", err)
	}

	if _, err := svc.Projects.Schemas.Commit(name, &pubsubv1.CommitSchemaRequest{
		Schema: &pubsubv1.Schema{Type: "AVRO", Definition: `{"type":"int"}`},
	}).Do(); err != nil {
		t.Fatalf("commit: %v", err)
	}

	inj.Set(inject.Rule{Operation: "GetSchema"},
		cerrors.New(cerrors.NotFound, "injected miss"), inject.Always{})

	got, err := svc.Projects.Schemas.DeleteRevision(name + "@" + first.RevisionId).Do()
	if err != nil || got.Name != name || got.RevisionId != first.RevisionId || got.Definition != first.Definition {
		t.Fatalf("delete revision = %+v, %v; want %s@%s with its definition", got, err, name, first.RevisionId)
	}

	if revs, lErr := svc.Projects.Schemas.ListRevisions(name).Do(); lErr != nil || len(revs.Schemas) != 1 {
		t.Fatalf("revisions after delete = %+v, %v; want 1", revs, lErr)
	}
}
