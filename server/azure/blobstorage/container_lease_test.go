package blobstorage_test

import (
	"bytes"
	"context"
	"io"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/streaming"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/appendblob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/bloberror"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/container"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/lease"
)

// TestSDKContainerLease drives Lease Container through the real azblob lease
// client: acquire, the lease headers on Get Container Properties and List
// Containers, Delete Container gated on the lease id, break, and release.
func TestSDKContainerLease(t *testing.T) {
	ctx := context.Background()
	e := newBlobEnv(t)
	cc := e.svc.ServiceClient().NewContainerClient("ctr1")

	lc, err := lease.NewContainerClient(cc, &lease.ContainerClientOptions{LeaseID: to.Ptr("11111111-1111-1111-1111-111111111111")})
	if err != nil {
		t.Fatalf("NewContainerClient: %v", err)
	}

	if _, err := lc.AcquireLease(ctx, -1, nil); err != nil {
		t.Fatalf("AcquireLease: %v", err)
	}

	props, err := cc.GetProperties(ctx, nil)
	if err != nil {
		t.Fatalf("GetProperties: %v", err)
	}

	if props.LeaseState == nil || *props.LeaseState != lease.StateTypeLeased ||
		props.LeaseStatus == nil || *props.LeaseStatus != lease.StatusTypeLocked ||
		props.LeaseDuration == nil || *props.LeaseDuration != lease.DurationTypeInfinite {
		t.Errorf("container lease props = %v/%v/%v, want leased/locked/infinite", props.LeaseState, props.LeaseStatus, props.LeaseDuration)
	}

	pager := e.svc.NewListContainersPager(nil)

	page, err := pager.NextPage(ctx)
	if err != nil {
		t.Fatalf("ListContainers: %v", err)
	}

	if got := page.ContainerItems[0].Properties.LeaseState; got == nil || *got != lease.StateTypeLeased {
		t.Errorf("listed lease state = %v, want leased", got)
	}

	if _, err := lc.AcquireLease(ctx, -1, nil); err != nil {
		t.Errorf("re-acquire with the same id must succeed: %v", err)
	}

	other, _ := lease.NewContainerClient(cc, &lease.ContainerClientOptions{LeaseID: to.Ptr("22222222-2222-2222-2222-222222222222")})
	if _, err := other.AcquireLease(ctx, -1, nil); !bloberror.HasCode(err, bloberror.LeaseAlreadyPresent) {
		t.Errorf("acquire with another id: %v, want LeaseAlreadyPresent", err)
	}

	if _, err := cc.Delete(ctx, nil); !bloberror.HasCode(err, bloberror.LeaseIDMissing) {
		t.Errorf("delete without lease id: %v, want LeaseIdMissing", err)
	}

	wrong := &container.DeleteOptions{AccessConditions: &container.AccessConditions{
		LeaseAccessConditions: &container.LeaseAccessConditions{LeaseID: to.Ptr("22222222-2222-2222-2222-222222222222")},
	}}
	if _, err := cc.Delete(ctx, wrong); !bloberror.HasCode(err, bloberror.LeaseIDMismatchWithContainerOperation) {
		t.Errorf("delete with wrong lease id: %v, want LeaseIdMismatchWithContainerOperation", err)
	}

	if _, err := lc.BreakLease(ctx, &lease.ContainerBreakOptions{BreakPeriod: to.Ptr(int32(0))}); err != nil {
		t.Fatalf("BreakLease: %v", err)
	}

	if _, err := lc.RenewLease(ctx, nil); !bloberror.HasCode(err, bloberror.LeaseIsBrokenAndCannotBeRenewed) {
		t.Errorf("renew a broken lease: %v, want LeaseIsBrokenAndCannotBeRenewed", err)
	}

	if _, err := lc.ReleaseLease(ctx, nil); err != nil {
		t.Fatalf("ReleaseLease: %v", err)
	}

	if _, err := cc.Delete(ctx, nil); err != nil {
		t.Fatalf("delete after release: %v", err)
	}
}

// TestSDKBlobLeaseHeaders checks Get Blob Properties and List Blobs report the
// blob lease, and that a bad lease duration is InvalidHeaderValue.
func TestSDKBlobLeaseHeaders(t *testing.T) {
	ctx := context.Background()
	e := newBlobEnv(t)

	if _, err := e.svc.UploadBuffer(ctx, "ctr1", "b.txt", []byte("x"), nil); err != nil {
		t.Fatalf("upload: %v", err)
	}

	bc := e.svc.ServiceClient().NewContainerClient("ctr1").NewBlobClient("b.txt")

	props, err := bc.GetProperties(ctx, nil)
	if err != nil {
		t.Fatalf("GetProperties: %v", err)
	}

	if props.LeaseState == nil || *props.LeaseState != lease.StateTypeAvailable ||
		props.LeaseStatus == nil || *props.LeaseStatus != lease.StatusTypeUnlocked {
		t.Errorf("unleased blob = %v/%v, want available/unlocked", props.LeaseState, props.LeaseStatus)
	}

	lc, _ := lease.NewBlobClient(bc, nil)
	if _, err := lc.AcquireLease(ctx, 5, nil); !bloberror.HasCode(err, bloberror.InvalidHeaderValue) {
		t.Errorf("acquire 5s lease: %v, want InvalidHeaderValue", err)
	}

	if _, err := lc.AcquireLease(ctx, 20, nil); err != nil {
		t.Fatalf("AcquireLease: %v", err)
	}

	page, err := e.svc.NewListBlobsFlatPager("ctr1", nil).NextPage(ctx)
	if err != nil {
		t.Fatalf("ListBlobs: %v", err)
	}

	p := page.Segment.BlobItems[0].Properties
	if p.LeaseState == nil || *p.LeaseState != lease.StateTypeLeased || p.LeaseDuration == nil || *p.LeaseDuration != lease.DurationTypeFixed {
		t.Errorf("listed blob lease = %v/%v, want leased/fixed", p.LeaseState, p.LeaseDuration)
	}
}

// TestSDKCreateContainerSettings checks Create Container stores the metadata
// (name case kept) and public access level it carries.
func TestSDKCreateContainerSettings(t *testing.T) {
	ctx := context.Background()
	e := newBlobEnv(t)
	cc := e.svc.ServiceClient().NewContainerClient("pubctr")

	_, err := cc.Create(ctx, &container.CreateOptions{
		Access:   to.Ptr(container.PublicAccessTypeBlob),
		Metadata: map[string]*string{"Color": to.Ptr("red")},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	props, err := cc.GetProperties(ctx, nil)
	if err != nil {
		t.Fatalf("GetProperties: %v", err)
	}

	if props.BlobPublicAccess == nil || *props.BlobPublicAccess != container.PublicAccessTypeBlob {
		t.Errorf("public access = %v, want blob", props.BlobPublicAccess)
	}

	if v := props.Metadata["Color"]; v == nil || *v != "red" {
		t.Errorf("metadata = %v, want Color=red", props.Metadata)
	}

	if _, err := cc.Create(ctx, nil); !bloberror.HasCode(err, bloberror.ContainerAlreadyExists) {
		t.Errorf("second create: %v, want ContainerAlreadyExists", err)
	}
}

// TestSDKAppendBlockConditions drives the Append Block position and max-size
// preconditions through the real appendblob client.
func TestSDKAppendBlockConditions(t *testing.T) {
	ctx := context.Background()
	e := newBlobEnv(t)

	ac, err := appendblob.NewClientWithNoCredential(e.base+"/ctr1/log", &appendblob.ClientOptions{ClientOptions: e.clientOpts()})
	if err != nil {
		t.Fatalf("appendblob.NewClient: %v", err)
	}

	if _, err := ac.Create(ctx, nil); err != nil {
		t.Fatalf("Create: %v", err)
	}

	if _, err := ac.AppendBlock(ctx, nopCloser("abc"), nil); err != nil {
		t.Fatalf("AppendBlock: %v", err)
	}

	_, err = ac.AppendBlock(ctx, nopCloser("d"), &appendblob.AppendBlockOptions{
		AppendPositionAccessConditions: &appendblob.AppendPositionAccessConditions{AppendPosition: to.Ptr(int64(0))},
	})
	if !bloberror.HasCode(err, bloberror.AppendPositionConditionNotMet) {
		t.Errorf("wrong append position: %v, want AppendPositionConditionNotMet", err)
	}

	_, err = ac.AppendBlock(ctx, nopCloser("de"), &appendblob.AppendBlockOptions{
		AppendPositionAccessConditions: &appendblob.AppendPositionAccessConditions{MaxSize: to.Ptr(int64(4))},
	})
	if !bloberror.HasCode(err, bloberror.MaxBlobSizeConditionNotMet) {
		t.Errorf("max size exceeded: %v, want MaxBlobSizeConditionNotMet", err)
	}

	resp, err := ac.AppendBlock(ctx, nopCloser("d"), &appendblob.AppendBlockOptions{
		AppendPositionAccessConditions: &appendblob.AppendPositionAccessConditions{AppendPosition: to.Ptr(int64(3))},
	})
	if err != nil || resp.BlobAppendOffset == nil || *resp.BlobAppendOffset != "3" {
		t.Errorf("append at 3: %v offset %v", err, resp.BlobAppendOffset)
	}

	bb := e.blockBlob(t, "/ctr1/log")
	if _, err := bb.CommitBlockList(ctx, []string{"bm9wZQ=="}, nil); !bloberror.HasCode(err, bloberror.InvalidBlockList) {
		t.Errorf("commit unknown block: %v, want InvalidBlockList", err)
	}
}

// TestSDKFindBlobsByTagsMissingContainer checks a container-scoped Find Blobs
// by Tags on a missing container is ContainerNotFound.
func TestSDKFindBlobsByTagsMissingContainer(t *testing.T) {
	e := newBlobEnv(t)

	_, err := e.svc.ServiceClient().NewContainerClient("nosuchctr").FilterBlobs(context.Background(), `"a"='b'`, nil)
	if !bloberror.HasCode(err, bloberror.ContainerNotFound) {
		t.Errorf("FilterBlobs on a missing container: %v, want ContainerNotFound", err)
	}
}

func nopCloser(s string) io.ReadSeekCloser {
	return streaming.NopCloser(bytes.NewReader([]byte(s)))
}
