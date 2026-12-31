package blobstorage

import (
	"context"
	"testing"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

func TestBlobRefusals(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{Name: "short container name", Reason: "OutOfRangeInput",
			Message: "The specified resource name length is not within the permissible limits.",
			Call:    func() error { return m.CheckContainerName("acct/a") }},
		{Name: "container name", Reason: "InvalidResourceName", Message: "The specified resource name contains invalid characters.",
			Call: func() error { return m.CheckContainerName("$a") }},
		{Name: "access level", Reason: "InvalidHeaderValue", Message: "x-ms-blob-public-access must be container or blob",
			Call: func() error { return m.CheckAccessLevel("all") }},
		{Name: "block id", Reason: "InvalidQueryParameterValue", Message: "missing blockid",
			Call: func() error { return m.StageBlock(ctx, "docs", "a", "", nil) }},
		{Name: "block list", Reason: "InvalidBlockList", Message: "InvalidArgument: block list is empty",
			Call: func() error { _, err := m.CommitBlockList(ctx, "docs", "a", nil, "", nil, nil); return err }},
		{Name: "tier", Reason: "MissingRequiredHeader", Message: "x-ms-access-tier is required",
			Call: func() error { _, err := m.SetBlobTier(ctx, "docs", "a", ""); return err }},
		{Name: "copy source", Message: "invalid x-ms-copy-source",
			Call: func() error { return m.CopyObject(ctx, "docs", "a", driver.CopySource{Bucket: "docs"}) }},
		{Name: "immutability date", Reason: "MissingRequiredHeader", Message: "x-ms-immutability-policy-until-date is required",
			Call: func() error {
				_, err := m.SetBlobImmutabilityPolicy(ctx, "docs", "a", driver.BlobImmutabilityPolicy{})
				return err
			}},
	})
}

func TestBlobDefaults(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	if err := m.CheckContainer("docs"); cerrors.ReasonOf(err) != "ContainerNotFound" {
		t.Errorf("missing container: err = %v", err)
	}

	if err := m.CreateBucket(ctx, "docs"); err != nil {
		t.Fatal(err)
	}

	if err := m.CheckContainer("docs"); err != nil {
		t.Errorf("container: err = %v", err)
	}

	if err := m.PutObject(ctx, "docs", "a", nil, "", nil); err != nil {
		t.Fatal(err)
	}

	info, err := m.HeadObject(ctx, "docs", "a")
	if err != nil || info.ContentType != "application/octet-stream" || info.BlobType != "BlockBlob" {
		t.Errorf("blob = %+v, %v, want the default content and blob type", info, err)
	}

	if err := m.SetBlobServiceProperties(ctx, "", driver.BlobServiceProperties{DeleteRetentionDays: 3}); err != nil {
		t.Fatal(err)
	}

	props, err := m.BlobServiceProperties(ctx, driver.AzureDefaultStorageAccount)
	if err != nil || props.DeleteRetentionDays != 3 {
		t.Errorf("properties of the default account = %+v, %v", props, err)
	}
}

func TestBlobConditions(t *testing.T) {
	m := newTestMock()

	at := func(year int) *time.Time {
		t := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
		return &t
	}
	past, future := at(1990), at(2100)

	blob := &driver.ObjectInfo{ETag: "e1", LastModified: time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)}

	writes := []struct {
		name     string
		cond     driver.AzureBlobConditions
		blob     *driver.ObjectInfo
		isCreate bool
		want     cerrors.Code
	}{
		{"create over a blob", driver.AzureBlobConditions{IfNoneMatch: "*"}, blob, true, cerrors.AlreadyExists},
		{"write over a blob", driver.AzureBlobConditions{IfNoneMatch: "*"}, blob, false, cerrors.Aborted},
		{"no blob", driver.AzureBlobConditions{IfMatch: "e1"}, nil, false, cerrors.Aborted},
		{"other etag", driver.AzureBlobConditions{IfMatch: "e2"}, blob, false, cerrors.Aborted},
		{"same etag", driver.AzureBlobConditions{IfNoneMatch: `"e1"`}, blob, false, cerrors.Aborted},
		{"modified", driver.AzureBlobConditions{IfUnmodifiedSince: past}, blob, false, cerrors.Aborted},
		{"not modified", driver.AzureBlobConditions{IfModifiedSince: future}, blob, false, cerrors.Aborted},
		{"bad date", driver.AzureBlobConditions{IfModifiedSince: &time.Time{}}, blob, false, cerrors.Aborted},
	}

	for _, tc := range writes {
		if err := m.CheckWriteConditions(&tc.cond, tc.blob, tc.isCreate); cerrors.GetCode(err) != tc.want {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}

	met := &driver.AzureBlobConditions{IfMatch: `"e1"`, IfNoneMatch: "e2", IfUnmodifiedSince: future, IfModifiedSince: past}
	if err := m.CheckWriteConditions(met, blob, false); err != nil {
		t.Errorf("met conditions: err = %v", err)
	}

	reads := []struct {
		cond        driver.AzureBlobConditions
		notModified bool
		refused     bool
	}{
		{driver.AzureBlobConditions{IfMatch: "e2"}, false, true},
		{driver.AzureBlobConditions{IfUnmodifiedSince: past}, false, true},
		{driver.AzureBlobConditions{IfMatch: "*", IfUnmodifiedSince: past}, false, false},
		{driver.AzureBlobConditions{IfNoneMatch: "e1"}, true, false},
		{driver.AzureBlobConditions{IfNoneMatch: "e2", IfModifiedSince: future}, false, false},
		{driver.AzureBlobConditions{IfModifiedSince: future}, true, false},
		{driver.AzureBlobConditions{IfModifiedSince: past}, false, false},
	}

	for _, tc := range reads {
		notModified, err := m.CheckReadConditions(&tc.cond, blob)
		if notModified != tc.notModified || (err != nil) != tc.refused {
			t.Errorf("read %+v = %v, %v", tc.cond, notModified, err)
		}
	}
}
