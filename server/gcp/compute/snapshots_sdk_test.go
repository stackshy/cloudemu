package compute_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	gcpcompute "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/compute/apiv1/computepb"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

func newSnapshotsSDKClient(t *testing.T, ts *httptest.Server) *gcpcompute.SnapshotsClient {
	t.Helper()

	ctx := context.Background()

	client, err := gcpcompute.NewSnapshotsRESTClient(ctx,
		option.WithEndpoint(ts.URL),
		option.WithoutAuthentication(),
		option.WithHTTPClient(ts.Client()),
	)
	if err != nil {
		t.Fatalf("NewSnapshotsRESTClient: %v", err)
	}

	t.Cleanup(func() { _ = client.Close() })

	return client
}

func newDisksSDKClientForSnap(t *testing.T, ts *httptest.Server) *gcpcompute.DisksClient {
	t.Helper()

	ctx := context.Background()

	client, err := gcpcompute.NewDisksRESTClient(ctx,
		option.WithEndpoint(ts.URL),
		option.WithoutAuthentication(),
		option.WithHTTPClient(ts.Client()),
	)
	if err != nil {
		t.Fatalf("NewDisksRESTClient: %v", err)
	}

	t.Cleanup(func() { _ = client.Close() })

	return client
}

// TestSDKSnapshotSourceDiskEcho proves snapshots.get echoes the caller's
// sourceDisk URL verbatim (previously a fabricated driver self-link) and
// returns a creationTimestamp.
func TestSDKSnapshotSourceDiskEcho(t *testing.T) {
	cloudP := cloudemu.NewGCP(config.WithGCPProjects(testProject))
	srv := gcpserver.New(gcpserver.Drivers{Compute: cloudP.GCE, Operations: cloudP.Operations})

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	ctx := context.Background()
	disksClient := newDisksSDKClientForSnap(t, ts)

	diskOp, err := disksClient.Insert(ctx, &computepb.InsertDiskRequest{
		Project: testProject, Zone: testZone,
		DiskResource: &computepb.Disk{Name: ptrStr("snapsrc"), SizeGb: ptrInt64(64)},
	})
	if err != nil {
		t.Fatalf("disk Insert: %v", err)
	}

	if err := diskOp.Wait(ctx); err != nil {
		t.Fatalf("disk wait: %v", err)
	}

	const wantSource = "projects/" + testProject + "/zones/" + testZone + "/disks/snapsrc"

	snapsClient := newSnapshotsSDKClient(t, ts)

	snapOp, err := snapsClient.Insert(ctx, &computepb.InsertSnapshotRequest{
		Project: testProject,
		SnapshotResource: &computepb.Snapshot{
			Name: ptrStr("snap-src-echo"), SourceDisk: ptrStr(wantSource),
		},
	})
	if err != nil {
		t.Fatalf("Insert: %v", err)
	}

	if err := snapOp.Wait(ctx); err != nil {
		t.Fatalf("Insert wait: %v", err)
	}

	got, err := snapsClient.Get(ctx, &computepb.GetSnapshotRequest{
		Project: testProject, Snapshot: "snap-src-echo",
	})
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.GetSourceDisk() != wantSource {
		t.Errorf("sourceDisk=%q want %q", got.GetSourceDisk(), wantSource)
	}

	if got.GetCreationTimestamp() == "" {
		t.Error("creationTimestamp is empty")
	}
}

func TestSDKSnapshotRoundTripGCP(t *testing.T) {
	cloudP := cloudemu.NewGCP(config.WithGCPProjects(testProject))
	srv := gcpserver.New(gcpserver.Drivers{Compute: cloudP.GCE, Operations: cloudP.Operations})

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	ctx := context.Background()

	// Create the source disk first.
	disksClient := newDisksSDKClientForSnap(t, ts)

	diskOp, err := disksClient.Insert(ctx, &computepb.InsertDiskRequest{
		Project: testProject, Zone: testZone,
		DiskResource: &computepb.Disk{
			Name:   ptrStr("src-disk"),
			SizeGb: ptrInt64(64),
			Type:   ptrStr("zones/" + testZone + "/diskTypes/pd-standard"),
		},
	})
	if err != nil {
		t.Fatalf("disk Insert: %v", err)
	}

	if err := diskOp.Wait(ctx); err != nil {
		t.Fatalf("disk wait: %v", err)
	}

	snapsClient := newSnapshotsSDKClient(t, ts)

	insertOp, err := snapsClient.Insert(ctx, &computepb.InsertSnapshotRequest{
		Project: testProject,
		SnapshotResource: &computepb.Snapshot{
			Name:       ptrStr("snap-1"),
			SourceDisk: ptrStr("projects/" + testProject + "/zones/" + testZone + "/disks/src-disk"),
		},
	})
	if err != nil {
		t.Fatalf("Insert: %v", err)
	}

	if err := insertOp.Wait(ctx); err != nil {
		t.Fatalf("Insert wait: %v", err)
	}

	got, err := snapsClient.Get(ctx, &computepb.GetSnapshotRequest{
		Project: testProject, Snapshot: "snap-1",
	})
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.GetName() != "snap-1" {
		t.Errorf("name=%s want snap-1", got.GetName())
	}

	it := snapsClient.List(ctx, &computepb.ListSnapshotsRequest{Project: testProject})

	found := false
	for {
		s, err := it.Next()
		if err != nil {
			break
		}

		if s.GetName() == "snap-1" {
			found = true
		}
	}

	if !found {
		t.Error("List did not return snap-1")
	}

	delOp, err := snapsClient.Delete(ctx, &computepb.DeleteSnapshotRequest{
		Project: testProject, Snapshot: "snap-1",
	})
	if err != nil {
		t.Fatalf("Delete: %v", err)
	}

	if err := delOp.Wait(ctx); err != nil {
		t.Errorf("Delete wait: %v", err)
	}
}

// TestGCESnapshotSourceDiskProjectAndZone verifies snapshots.insert resolves
// sourceDisk within the named project and zone, returning 404 when the disk
// does not exist there (even if a same-named disk exists elsewhere).
func TestGCESnapshotSourceDiskProjectAndZone(t *testing.T) {
	ts := newGCPServer(t)

	expectCode(t, ts, http.StatusOK, http.MethodPost,
		"/compute/v1/projects/p-1/zones/us-central1-a/disks",
		`{"name":"b03-disk","sizeGb":"10"}`)

	for _, tc := range []struct {
		name, source string
		want         int
		wantSub      string
	}{
		{"wrong-proj-and-zone", "projects/other-proj/zones/europe-west1-b/disks/b03-disk", http.StatusNotFound, "projects/other-proj/zones/europe-west1-b/disks/b03-disk"},
		{"wrong-proj", "projects/other-proj/zones/us-central1-a/disks/b03-disk", http.StatusNotFound, "projects/other-proj/zones/us-central1-a/disks/b03-disk"},
		{"wrong-zone", "projects/p-1/zones/europe-west1-b/disks/b03-disk", http.StatusNotFound, "projects/p-1/zones/europe-west1-b/disks/b03-disk"},
		{"valid", "projects/p-1/zones/us-central1-a/disks/b03-disk", http.StatusOK, ""},
		{"valid-full-url", "https://www.googleapis.com/compute/v1/projects/p-1/zones/us-central1-a/disks/b03-disk", http.StatusOK, ""},
		{"regional", "projects/p-1/regions/us-central1/disks/b03-disk", http.StatusNotFound, "projects/p-1/regions/us-central1/disks/b03-disk"},
		{"valid-zone-rel", "zones/us-central1-a/disks/b03-disk", http.StatusOK, ""},
	} {
		out := expectCode(t, ts, tc.want, http.MethodPost,
			"/compute/v1/projects/p-1/global/snapshots",
			`{"name":"snap-`+tc.name+`","sourceDisk":"`+tc.source+`"}`)
		if tc.wantSub != "" {
			if msg := errorMessage(out); !strings.Contains(msg, tc.wantSub) {
				t.Errorf("%s: message=%q, want it to contain %q", tc.name, msg, tc.wantSub)
			}
		}
	}
}

// TestGCESnapshotNameValidation verifies snapshots.insert and
// disks.createSnapshot enforce RFC 1035 snapshot naming rules.
func TestGCESnapshotNameValidation(t *testing.T) {
	ts := newGCPServer(t)

	expectCode(t, ts, http.StatusOK, http.MethodPost,
		"/compute/v1/projects/p-1/zones/us-central1-a/disks",
		`{"name":"b16-d","sizeGb":"10"}`)

	for _, bad := range []string{"BAD_SNAP!", "INVALID_SNAP_2!", "1starts-with-digit", "ends-with-dash-", "has_underscore"} {
		out := expectCode(t, ts, http.StatusBadRequest, http.MethodPost,
			"/compute/v1/projects/p-1/global/snapshots",
			`{"name":"`+bad+`","sourceDisk":"projects/p-1/zones/us-central1-a/disks/b16-d"}`)
		if msg := errorMessage(out); !strings.Contains(msg, "'resource.name': '"+bad+"'") {
			t.Errorf("snapshots.insert(%q): message=%q, want field and value", bad, msg)
		}

		out = expectCode(t, ts, http.StatusBadRequest, http.MethodPost,
			"/compute/v1/projects/p-1/zones/us-central1-a/disks/b16-d/createSnapshot",
			`{"name":"`+bad+`"}`)
		if msg := errorMessage(out); !strings.Contains(msg, "'resource.name': '"+bad+"'") {
			t.Errorf("disks.createSnapshot(%q): message=%q, want field and value", bad, msg)
		}
	}

	// Valid RFC 1035 names (1-char and normal hyphenated) still succeed.
	expectCode(t, ts, http.StatusOK, http.MethodPost,
		"/compute/v1/projects/p-1/global/snapshots",
		`{"name":"a","sourceDisk":"projects/p-1/zones/us-central1-a/disks/b16-d"}`)
	expectCode(t, ts, http.StatusOK, http.MethodPost,
		"/compute/v1/projects/p-1/zones/us-central1-a/disks/b16-d/createSnapshot",
		`{"name":"valid-snap-1"}`)
}
