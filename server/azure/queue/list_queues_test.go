package queue_test

import (
	"context"
	"encoding/base64"
	"regexp"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azqueue"
)

// TestSDKListQueuesPaging checks List Queues returns queues in name order,
// honors maxresults with a NextMarker the pager follows, and carries metadata
// for include=metadata.
func TestSDKListQueuesPaging(t *testing.T) {
	svc, _ := newFullServerClient(t)
	ctx := context.Background()

	for _, name := range []string{"qqc", "qqa", "qqb"} {
		if _, err := svc.CreateQueue(ctx, name, &azqueue.CreateOptions{
			Metadata: map[string]*string{"Color": to.Ptr(name)},
		}); err != nil {
			t.Fatalf("CreateQueue %s: %v", name, err)
		}
	}

	pager := svc.NewListQueuesPager(&azqueue.ListQueuesOptions{
		MaxResults: to.Ptr(int32(2)),
		Include:    azqueue.ListQueuesInclude{Metadata: true},
	})

	var (
		names []string
		pages int
	)

	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			t.Fatalf("NextPage: %v", err)
		}

		pages++

		if len(page.Queues) > 2 {
			t.Errorf("page has %d queues, want at most 2", len(page.Queues))
		}

		for _, q := range page.Queues {
			names = append(names, *q.Name)

			// The azqueue XML decoder lower-cases metadata element names.
			if v := q.Metadata["color"]; v == nil || *v != *q.Name {
				t.Errorf("queue %s metadata = %v, want Color=%s", *q.Name, q.Metadata, *q.Name)
			}
		}
	}

	if pages != 2 || len(names) != 3 || names[0] != "qqa" || names[1] != "qqb" || names[2] != "qqc" {
		t.Errorf("listed %v over %d pages, want [qqa qqb qqc] over 2", names, pages)
	}

	if _, err := svc.NewListQueuesPager(&azqueue.ListQueuesOptions{MaxResults: to.Ptr(int32(5001))}).NextPage(ctx); !hasErrorCode(err, "OutOfRangeQueryParameterValue") {
		t.Errorf("maxresults 5001: %v, want OutOfRangeQueryParameterValue", err)
	}
}

// TestSDKMessageIDsAndPopReceipts checks message ids are GUIDs and pop
// receipts are opaque base64 that Delete and Update Message accept back.
func TestSDKMessageIDsAndPopReceipts(t *testing.T) {
	svc, ts := newFullServerClient(t)
	ctx := context.Background()

	if _, err := svc.CreateQueue(ctx, "ids", nil); err != nil {
		t.Fatalf("CreateQueue: %v", err)
	}

	qc := queueClientFor(t, ts, "ids")

	sent, err := qc.EnqueueMessage(ctx, "hello", nil)
	if err != nil {
		t.Fatalf("EnqueueMessage: %v", err)
	}

	guid := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	msg := sent.Messages[0]

	if !guid.MatchString(*msg.MessageID) {
		t.Errorf("MessageId %q is not a GUID", *msg.MessageID)
	}

	if _, err := base64.StdEncoding.DecodeString(*msg.PopReceipt); err != nil {
		t.Errorf("PopReceipt %q is not base64: %v", *msg.PopReceipt, err)
	}

	got, err := qc.DequeueMessage(ctx, nil)
	if err != nil {
		t.Fatalf("DequeueMessage: %v", err)
	}

	m := got.Messages[0]

	upd, err := qc.UpdateMessage(ctx, *m.MessageID, *m.PopReceipt, "changed", nil)
	if err != nil {
		t.Fatalf("UpdateMessage: %v", err)
	}

	if _, err := qc.DeleteMessage(ctx, *m.MessageID, *upd.PopReceipt, nil); err != nil {
		t.Fatalf("DeleteMessage with the updated pop receipt: %v", err)
	}
}
