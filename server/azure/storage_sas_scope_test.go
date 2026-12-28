package azure

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/data/aztables"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/bloberror"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// serviceBody sends a request to a service of the account and returns the
// status and the body.
func (e *storageAuthEnv) serviceBody(t *testing.T, service, method, target, body string) (status int, got string) {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), method, e.srv.URL+"/"+target, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}

	req.Host = storageTestAccount + "." + service + ".core.windows.net"

	resp, err := e.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}

	return resp.StatusCode, string(data)
}

// TestTableSASKeyRangeWithSelect: the key range of a table SAS holds for a
// query that selects neither key, on every page of it.
func TestTableSASKeyRangeWithSelect(t *testing.T) {
	ctx := context.Background()
	e := newStorageAuthEnv(t, true, config.RealClock{})

	table := storagedriver.AzureContainerKey(storageTestAccount, "mine")
	if err := e.cloud.TableStorage.CreateTable(ctx, table); err != nil {
		t.Fatal(err)
	}

	for _, key := range []string{"a1", "m1", "m2", "m3", "z1"} {
		if _, err := e.cloud.TableStorage.InsertEntity(ctx, table, key[:1], key[1:], map[string]any{
			"PartitionKey": key[:1], "RowKey": key[1:], "Secret": "S-" + key,
		}); err != nil {
			t.Fatal(err)
		}
	}

	tests := []struct {
		name string
		keys []string
		top  int32
		want string
	}{
		{"an end only", []string{"epk", "m"}, 0, "S-a1 S-m1 S-m2 S-m3"},
		{"one partition", []string{"spk", "m", "epk", "m"}, 0, "S-m1 S-m2 S-m3"},
		{"one partition in pages", []string{"spk", "m", "epk", "m"}, 1, "S-m1 S-m2 S-m3"},
		{"some rows in pages", []string{"spk", "m", "srk", "2", "epk", "m", "erk", "3"}, 1, "S-m2 S-m3"},
		{"no range", nil, 2, "S-a1 S-m1 S-m2 S-m3 S-z1"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			token := e.signedQuery(append([]string{"tn", "mine", "sp", "r"}, tt.keys...)...)

			c, err := aztables.NewClientWithNoCredential(e.url()+"mine?"+token,
				&aztables.ClientOptions{ClientOptions: sdkconfig.AzureClientOptions(e.srv.URL, e.srv.Client()).ClientOptions})
			if err != nil {
				t.Fatal(err)
			}

			sel := "Secret"
			opts := &aztables.ListEntitiesOptions{Select: &sel}

			if tt.top > 0 {
				opts.Top = &tt.top
			}

			var got []string

			for pager := c.NewListEntitiesPager(opts); pager.More(); {
				page, err := pager.NextPage(ctx)
				if err != nil {
					t.Fatal(err)
				}

				if tt.top > 0 && (len(page.Entities) == 0 || len(page.Entities) > int(tt.top)) {
					t.Errorf("a page holds %d entities, want 1 to %d", len(page.Entities), tt.top)
				}

				for _, ent := range page.Entities {
					_, after, _ := strings.Cut(string(ent), `"Secret":"`)
					secret, _, _ := strings.Cut(after, `"`)
					got = append(got, secret)
				}
			}

			if s := strings.Join(got, " "); s != tt.want {
				t.Errorf("the query returned %q, want %q", s, tt.want)
			}
		})
	}
}

// TestQueueReadSASNeverDequeues: with r alone a queue SAS peeks, however the
// request writes true, and hides no message.
func TestQueueReadSASNeverDequeues(t *testing.T) {
	e := newStorageAuthEnv(t, true, config.RealClock{})
	token := func(sp string) string { return e.signedQuery("ss", "q", "srt", "sco", "sp", sp) }

	if status, body := e.serviceBody(t, "queue", http.MethodPut, "que?"+token("c"), ""); status != http.StatusCreated {
		t.Fatalf("create queue: %d %s", status, body)
	}

	if status, body := e.serviceBody(t, "queue", http.MethodPost, "que/messages?"+token("a"),
		"<QueueMessage><MessageText>hi</MessageText></QueueMessage>"); status != http.StatusCreated {
		t.Fatalf("put message: %d %s", status, body)
	}

	for _, value := range []string{"true", "True", "TRUE"} {
		status, body := e.serviceBody(t, "queue", http.MethodGet, "que/messages?peekonly="+value+"&"+token("r"), "")
		if status != http.StatusOK || !strings.Contains(body, "hi") || strings.Contains(body, "PopReceipt") {
			t.Errorf("peekonly=%s: %d %s, want the message without a pop receipt", value, status, body)
		}
	}

	for _, value := range []string{"false", "1", ""} {
		if status, body := e.serviceBody(t, "queue", http.MethodGet, "que/messages?peekonly="+value+"&"+token("r"), ""); status != http.StatusForbidden {
			t.Errorf("peekonly=%q with r alone: %d %s, want 403", value, status, body)
		}
	}
}

// TestSnapshotSASOpensOnlyItsSnapshot: a SAS for one snapshot copies and
// deletes that snapshot, never the live blob.
func TestSnapshotSASOpensOnlyItsSnapshot(t *testing.T) {
	ctx := context.Background()
	e := newStorageAuthEnv(t, true, config.RealClock{})
	c := e.withBlob(t)

	snap, err := c.ServiceClient().NewContainerClient("ctr").NewBlobClient("blob").CreateSnapshot(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := c.UploadBuffer(ctx, "ctr", "blob", []byte("live"), nil); err != nil {
		t.Fatal(err)
	}

	read := func(name string) string {
		resp, err := c.DownloadStream(ctx, "ctr", name, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()

		data, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}

		return string(data)
	}

	source := e.url() + "ctr/blob?" + e.signedQuery("sr", "bs", "sp", "r", "snapshot", *snap.Snapshot)
	if status, code := e.call(t, http.MethodPut, "ctr/copy?"+e.signedQuery("sp", "cw"), "", map[string]string{"X-Ms-Copy-Source": source}); status != http.StatusAccepted {
		t.Fatalf("copy the snapshot: %d %s", status, code)
	}

	if got := read("copy"); got != "data" {
		t.Errorf("the copy holds %q, want the snapshot's data", got)
	}

	target := "ctr/blob?" + e.signedQuery("sr", "bs", "sp", "d", "snapshot", *snap.Snapshot)
	if status, code := e.call(t, http.MethodDelete, target, "", map[string]string{"X-Ms-Delete-Snapshots": "include"}); status != http.StatusBadRequest {
		t.Errorf("delete with x-ms-delete-snapshots: %d %s, want 400", status, code)
	}

	if status, code := e.call(t, http.MethodDelete, target, "", nil); status != http.StatusAccepted {
		t.Errorf("delete the snapshot: %d %s, want 202", status, code)
	}

	if got := read("blob"); got != "live" {
		t.Errorf("the live blob holds %q", got)
	}

	gone, err := c.ServiceClient().NewContainerClient("ctr").NewBlobClient("blob").WithSnapshot(*snap.Snapshot)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := gone.GetProperties(ctx, nil); !bloberror.HasCode(err, bloberror.BlobNotFound) {
		t.Errorf("the deleted snapshot: %v, want BlobNotFound", err)
	}
}
