package blobstorage

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/azure/eventgrid"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// deliveredEvent mirrors the Event Grid schema envelope POSTed to a WebHook
// subscriber, decoded from the blob event the producer emits.
type deliveredEvent struct {
	ID          string          `json:"id"`
	Topic       string          `json:"topic"`
	Subject     string          `json:"subject"`
	EventType   string          `json:"eventType"`
	Data        json.RawMessage `json:"data"`
	DataVersion string          `json:"dataVersion"`
}

// blobWebhookReceiver records the blob events delivered to it. It leaves out the
// validation event that every new webhook subscription gets.
type blobWebhookReceiver struct {
	*httptest.Server

	mu    sync.Mutex
	calls []deliveredEvent
}

func newBlobWebhookReceiver(t *testing.T) *blobWebhookReceiver {
	t.Helper()

	rc := &blobWebhookReceiver{}
	rc.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var batch []deliveredEvent
		if err := json.NewDecoder(r.Body).Decode(&batch); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		rc.mu.Lock()
		for _, ev := range batch {
			if ev.EventType != "Microsoft.EventGrid.SubscriptionValidationEvent" {
				rc.calls = append(rc.calls, ev)
			}
		}
		rc.mu.Unlock()

		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(rc.Close)

	return rc
}

func (rc *blobWebhookReceiver) events() []deliveredEvent {
	rc.mu.Lock()
	defer rc.mu.Unlock()

	out := make([]deliveredEvent, len(rc.calls))
	copy(out, rc.calls)

	return out
}

// wait returns the events delivered so far once there are n. Deliveries run after
// the publish returned.
func (rc *blobWebhookReceiver) wait(t *testing.T, n int) []deliveredEvent {
	t.Helper()

	require.Eventually(t, func() bool { return len(rc.events()) >= n }, 5*time.Second, 5*time.Millisecond)

	return rc.events()
}

// blobSubscriptionProps builds the raw ARM EventSubscription properties JSON a
// system-topic subscription carries: an optional filter plus a WebHook
// destination pointing at the receiver.
func blobSubscriptionProps(endpointURL string, filter map[string]any) string {
	props := map[string]any{
		"destination": map[string]any{
			"endpointType": "WebHook",
			"properties":   map[string]any{"endpointUrl": endpointURL},
		},
	}
	if filter != nil {
		props["filter"] = filter
	}

	b, _ := json.Marshal(props)

	return string(b)
}

// accountTopic is the system topic of the storage account.
var accountTopic = ebdriver.EventGridRef{Subscription: "s", ResourceGroup: "rg", Name: "account"}

// newWiredMocks builds a blob mock wired to an Event Grid mock that share a
// clock, plus a system topic (a bus named for the storage account) that blob
// events route to.
func newWiredMocks(t *testing.T) (*Mock, *eventgrid.Mock) {
	t.Helper()

	clk := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(clk), config.WithRegion("eastus"))

	eg := eventgrid.New(opts)
	bm := New(opts)
	bm.SetEventGridPublisher(eg)

	// Blob events are system-topic-sourced (they carry the account id on Topic),
	// so they reach the subscribers of the account's system topic, not of a
	// custom topic.
	_, err := eg.CreateOrUpdateSystemTopic(context.Background(), accountTopic, ebdriver.EventGridSystemTopicInput{
		Source: "/subscriptions/s/resourceGroups/rg/providers/Microsoft.Storage/storageAccounts/" + AccountName,
	})
	require.NoError(t, err)

	return bm, eg
}

func subscribe(t *testing.T, eg *eventgrid.Mock, name, url string, filter map[string]any) {
	t.Helper()

	require.NoError(t, eg.PutSystemTopicSubscription(context.Background(), accountTopic, ebdriver.EventGridSubscription{
		Name: name, Properties: json.RawMessage(blobSubscriptionProps(url, filter)),
	}))
}

// TestBlobCreatedEmitsToSubscriber covers case (a): a PUT delivers a
// Microsoft.Storage.BlobCreated event to a system-topic subscriber with the
// correct subject and data.
func TestBlobCreatedEmitsToSubscriber(t *testing.T) {
	receiver := newBlobWebhookReceiver(t)
	bm, eg := newWiredMocks(t)
	ctx := context.Background()

	subscribe(t, eg, "sub1", receiver.URL, map[string]any{
		"includedEventTypes": []string{eventTypeBlobCreated},
	})

	require.NoError(t, bm.CreateBucket(ctx, "images"))
	require.NoError(t, bm.PutObject(ctx, "images", "cat.png", []byte("hello"), "image/png", nil))

	got := receiver.wait(t, 1)
	require.Len(t, got, 1)
	assert.Equal(t, eventTypeBlobCreated, got[0].EventType)
	assert.Equal(t, "/blobServices/default/containers/images/blobs/cat.png", got[0].Subject)
	assert.Equal(t, blobEventDataVersion, got[0].DataVersion)

	var data map[string]any
	require.NoError(t, json.Unmarshal(got[0].Data, &data))
	assert.Equal(t, blobEventAPICreate, data["api"])
	assert.Equal(t, "BlockBlob", data["blobType"])
	assert.Equal(t, "image/png", data["contentType"])
	assert.EqualValues(t, 5, data["contentLength"])
	assert.Equal(t, "https://cloudemu.blob.core.windows.net/images/cat.png", data["url"])
	assert.NotEmpty(t, data["eTag"])
	assert.NotEmpty(t, data["sequencer"])
	// topic is the storage account's ARM id (the source resource), not the Event
	// Grid topic the subscription hangs off.
	assert.Contains(t, got[0].Topic, "/providers/Microsoft.Storage/storageAccounts/cloudemu")
}

// TestBlobCreatedEmitsOnCommitBlockList covers the block-list upload path (the
// standard SDK path for large blobs): StageBlock + CommitBlockList delivers a
// Microsoft.Storage.BlobCreated event stamped api=PutBlockList.
func TestBlobCreatedEmitsOnCommitBlockList(t *testing.T) {
	receiver := newBlobWebhookReceiver(t)
	bm, eg := newWiredMocks(t)
	ctx := context.Background()

	subscribe(t, eg, "sub1", receiver.URL, map[string]any{
		"includedEventTypes": []string{eventTypeBlobCreated},
	})

	require.NoError(t, bm.CreateBucket(ctx, "big"))
	require.NoError(t, bm.StageBlock(ctx, "big", "large.bin", "b1", []byte("foo")))
	require.NoError(t, bm.StageBlock(ctx, "big", "large.bin", "b2", []byte("bar")))
	_, err := bm.CommitBlockList(ctx, "big", "large.bin",
		[]driver.BlockListEntry{
			{ID: "b1", List: driver.BlockListLatest},
			{ID: "b2", List: driver.BlockListLatest},
		}, "application/octet-stream", nil, nil)
	require.NoError(t, err)

	got := receiver.wait(t, 1)
	require.Len(t, got, 1)
	assert.Equal(t, eventTypeBlobCreated, got[0].EventType)
	assert.Equal(t, "/blobServices/default/containers/big/blobs/large.bin", got[0].Subject)

	var data map[string]any
	require.NoError(t, json.Unmarshal(got[0].Data, &data))
	assert.Equal(t, blobEventAPIPutBlockList, data["api"])
	assert.EqualValues(t, 6, data["contentLength"])
	assert.NotEmpty(t, data["eTag"])
	assert.Equal(t, "https://cloudemu.blob.core.windows.net/big/large.bin", data["url"])
}

// TestBlobCreatedEmitsOnCopyBlob covers the copy path: CopyObject delivers a
// Microsoft.Storage.BlobCreated event stamped api=CopyBlob on completion (the
// destination blob exists), with the destination subject.
func TestBlobCreatedEmitsOnCopyBlob(t *testing.T) {
	receiver := newBlobWebhookReceiver(t)
	bm, eg := newWiredMocks(t)
	ctx := context.Background()

	subscribe(t, eg, "sub1", receiver.URL, map[string]any{
		"includedEventTypes": []string{eventTypeBlobCreated},
	})

	require.NoError(t, bm.CreateBucket(ctx, "src"))
	require.NoError(t, bm.CreateBucket(ctx, "dst"))
	require.NoError(t, bm.PutObject(ctx, "src", "orig.txt", []byte("hello"), "text/plain", nil))

	require.NoError(t, bm.CopyObject(ctx, "dst", "copy.txt", driver.CopySource{Bucket: "src", Key: "orig.txt"}))

	// Two BlobCreated events: the source PutObject (PutBlob) and the copy
	// (CopyBlob), which Event Grid delivers in no fixed order.
	got := receiver.wait(t, 2)
	require.Len(t, got, 2)
	slices.SortFunc(got, func(a, b deliveredEvent) int { return strings.Compare(b.Subject, a.Subject) })

	var copyData map[string]any
	require.NoError(t, json.Unmarshal(got[1].Data, &copyData))
	assert.Equal(t, eventTypeBlobCreated, got[1].EventType)
	assert.Equal(t, "/blobServices/default/containers/dst/blobs/copy.txt", got[1].Subject)
	assert.Equal(t, blobEventAPICopyBlob, copyData["api"])
	assert.EqualValues(t, 5, copyData["contentLength"])
	assert.Equal(t, "https://cloudemu.blob.core.windows.net/dst/copy.txt", copyData["url"])
}

// TestBlockListAndCopySucceedWithoutPublisher covers the nil-publisher safety of
// both new emit paths: with no Event Grid publisher wired, CommitBlockList and
// CopyObject still succeed (no panic).
func TestBlockListAndCopySucceedWithoutPublisher(t *testing.T) {
	bm := newTestMock() // no SetEventGridPublisher
	ctx := context.Background()

	require.NoError(t, bm.CreateBucket(ctx, "src"))
	require.NoError(t, bm.CreateBucket(ctx, "dst"))

	require.NoError(t, bm.StageBlock(ctx, "src", "k", "b1", []byte("foo")))
	_, err := bm.CommitBlockList(ctx, "src", "k",
		[]driver.BlockListEntry{{ID: "b1", List: driver.BlockListLatest}},
		"text/plain", nil, nil)
	require.NoError(t, err)

	require.NoError(t, bm.CopyObject(ctx, "dst", "k", driver.CopySource{Bucket: "src", Key: "k"}))

	obj, err := bm.GetObject(ctx, "dst", "k")
	require.NoError(t, err)
	assert.Equal(t, []byte("foo"), obj.Data)
}

// TestBlobDeletedEmitsToSubscriber covers case (b): a DELETE delivers a
// Microsoft.Storage.BlobDeleted event.
func TestBlobDeletedEmitsToSubscriber(t *testing.T) {
	receiver := newBlobWebhookReceiver(t)
	bm, eg := newWiredMocks(t)
	ctx := context.Background()

	subscribe(t, eg, "sub1", receiver.URL, map[string]any{
		"includedEventTypes": []string{eventTypeBlobDeleted},
	})

	require.NoError(t, bm.CreateBucket(ctx, "docs"))
	require.NoError(t, bm.PutObject(ctx, "docs", "a.txt", []byte("hi"), "text/plain", nil))
	require.NoError(t, bm.DeleteObject(ctx, "docs", "a.txt"))

	got := receiver.wait(t, 1)
	require.Len(t, got, 1)
	assert.Equal(t, eventTypeBlobDeleted, got[0].EventType)
	assert.Equal(t, "/blobServices/default/containers/docs/blobs/a.txt", got[0].Subject)

	var data map[string]any
	require.NoError(t, json.Unmarshal(got[0].Data, &data))
	assert.Equal(t, blobEventAPIDelete, data["api"])
	// A delete omits eTag/contentLength (the bytes are gone), matching real Azure.
	assert.NotContains(t, data, "eTag")
	assert.NotContains(t, data, "contentLength")
}

// TestBlobEventSubjectPrefixFilterDropsOtherContainers covers case (c): a
// subscription filtering on a container path prefix drops events from other
// containers.
func TestBlobEventSubjectPrefixFilterDropsOtherContainers(t *testing.T) {
	receiver := newBlobWebhookReceiver(t)
	bm, eg := newWiredMocks(t)
	ctx := context.Background()

	subscribe(t, eg, "sub1", receiver.URL, map[string]any{
		"subjectBeginsWith": "/blobServices/default/containers/wanted/",
	})

	require.NoError(t, bm.CreateBucket(ctx, "wanted"))
	require.NoError(t, bm.CreateBucket(ctx, "other"))
	require.NoError(t, bm.PutObject(ctx, "other", "skip.txt", []byte("x"), "text/plain", nil))
	require.NoError(t, bm.PutObject(ctx, "wanted", "keep.txt", []byte("y"), "text/plain", nil))

	got := receiver.wait(t, 1)
	require.Len(t, got, 1)
	assert.Equal(t, "/blobServices/default/containers/wanted/blobs/keep.txt", got[0].Subject)
}

// TestBlobWriteSucceedsWithoutPublisher covers case (d): with no Event Grid
// publisher wired, blob writes and deletes still succeed (no panic).
func TestBlobWriteSucceedsWithoutPublisher(t *testing.T) {
	bm := newTestMock() // no SetEventGridPublisher
	ctx := context.Background()

	require.NoError(t, bm.CreateBucket(ctx, "c"))
	require.NoError(t, bm.PutObject(ctx, "c", "k", []byte("v"), "text/plain", nil))

	obj, err := bm.GetObject(ctx, "c", "k")
	require.NoError(t, err)
	assert.Equal(t, []byte("v"), obj.Data)
	require.NoError(t, bm.DeleteObject(ctx, "c", "k"))
}

// TestBlobEventNoSubscriptionNoDelivery covers case (e) on the producer side:
// with a wired publisher but no matching subscription, the blob write still
// succeeds and nothing is delivered.
func TestBlobEventNoSubscriptionNoDelivery(t *testing.T) {
	receiver := newBlobWebhookReceiver(t)
	bm, eg := newWiredMocks(t)
	ctx := context.Background()

	// Subscription only accepts BlobDeleted; a BlobCreated must not reach it.
	subscribe(t, eg, "sub1", receiver.URL, map[string]any{
		"includedEventTypes": []string{eventTypeBlobDeleted},
	})

	require.NoError(t, bm.CreateBucket(ctx, "c"))
	require.NoError(t, bm.PutObject(ctx, "c", "k", []byte("v"), "text/plain", nil))

	time.Sleep(100 * time.Millisecond) // a delivery would arrive after PutObject returned

	assert.Empty(t, receiver.events())
}
