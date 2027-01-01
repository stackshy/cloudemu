package queue_test

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azqueue"
)

func hasErrorCode(err error, code string) bool {
	var respErr *azcore.ResponseError

	return errors.As(err, &respErr) && respErr.ErrorCode == code
}

// Create Queue rejects names outside the Azure naming rules with 400
// InvalidResourceName instead of creating the queue.
func TestSDKCreateQueueInvalidName(t *testing.T) {
	svc, _ := newFullServerClient(t)
	ctx := context.Background()

	for _, name := range []string{"Bad_Q", "-lead", "dou--ble", "trail-"} {
		_, err := svc.CreateQueue(ctx, name, nil)
		if !hasErrorCode(err, "InvalidResourceName") {
			t.Errorf("create queue %q: want InvalidResourceName, got %v", name, err)
		}
	}

	// A length violation is OutOfRangeInput, not InvalidResourceName.
	for _, name := range []string{"ab", strings.Repeat("q", 64)} {
		_, err := svc.CreateQueue(ctx, name, nil)
		if !hasErrorCode(err, "OutOfRangeInput") {
			t.Errorf("create queue %q: want OutOfRangeInput, got %v", name, err)
		}
	}

	if _, err := svc.CreateQueue(ctx, "good-queue1", nil); err != nil {
		t.Errorf("create valid queue: %v", err)
	}
}

func hasStatusAndCode(err error, status int, code string) bool {
	var respErr *azcore.ResponseError
	if !errors.As(err, &respErr) {
		return false
	}

	return respErr.StatusCode == status && respErr.ErrorCode == code
}

// TestCreateAndSetQueueInvalidMetadata covers #2570 (AZ-312): non-identifier
// metadata names are rejected with 400 InvalidMetadata on create and Set Queue
// Metadata so List Queues XML remains well-formed.
func TestCreateAndSetQueueInvalidMetadata(t *testing.T) {
	svc, srv := newFullServerClient(t)
	ctx := context.Background()

	// Create with x-ms-meta-1bad via the real SDK must fail with 400 InvalidMetadata.
	badQ := svc.NewQueueClient("meta2")
	if _, err := badQ.Create(ctx, &azqueue.CreateOptions{Metadata: map[string]*string{"1bad": to.Ptr("x")}}); !hasStatusAndCode(err, http.StatusBadRequest, "InvalidMetadata") {
		t.Fatalf("create with 1bad: err = %v, want 400 InvalidMetadata", err)
	}

	// Valid queue with valid metadata succeeds.
	q := svc.NewQueueClient("metaok")
	if _, err := q.Create(ctx, &azqueue.CreateOptions{Metadata: map[string]*string{"good_1": to.Ptr("ok")}}); err != nil {
		t.Fatalf("create valid queue: %v", err)
	}

	// Set Queue Metadata with invalid key via the real SDK must fail with 400 InvalidMetadata.
	if _, err := q.SetMetadata(ctx, &azqueue.SetMetadataOptions{Metadata: map[string]*string{"1bad": to.Ptr("x")}}); !hasStatusAndCode(err, http.StatusBadRequest, "InvalidMetadata") {
		t.Fatalf("set metadata with 1bad: err = %v, want 400 InvalidMetadata", err)
	}

	// List Queues with include=metadata produces valid XML.
	listResp, err := srv.Client().Get(srv.URL + "/?comp=list&include=metadata")
	if err != nil {
		t.Fatalf("GET list queues: %v", err)
	}

	listXML, _ := io.ReadAll(listResp.Body)
	_ = listResp.Body.Close()

	if listResp.StatusCode != http.StatusOK {
		t.Fatalf("list queues status=%d body=%s", listResp.StatusCode, listXML)
	}

	var parsed struct{}
	if err := xml.Unmarshal(listXML, &parsed); err != nil {
		t.Fatalf("list queues XML invalid: %v\n%s", err, listXML)
	}
}
