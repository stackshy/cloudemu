package objectstorage

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// ListObjects lists the bucket's objects. As in OCI, a page token is the name
// of the object the page starts with: any name works, whether or not an
// object has it.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) ListObjects(_ context.Context, bucket string, opts driver.ListOptions) (*driver.ListResult, error) {
	items, prefixes, next, err := listPage(m, bucket, &opts, infoOf)
	if err != nil {
		return nil, err
	}

	m.emitMetric("ListRequests", 1, "Count", bucket)

	return &driver.ListResult{Objects: items, CommonPrefixes: prefixes, NextPageToken: next, IsTruncated: next != ""}, nil
}

// ListObjectDetails is ListObjects in OCI's shape, carrying the storage tier
// and MD5 the portable ObjectInfo has no field for.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) ListObjectDetails(
	_ context.Context, bucket string, opts driver.ListOptions,
) (items []driver.OCIObjectDetails, prefixes []string, nextPageToken string, err error) {
	return listPage(m, bucket, &opts, detailsOf)
}

// listPage reads one page of a bucket's objects under mu, which guards their
// fields.
func listPage[T any](
	m *Mock, bucket string, opts *driver.ListOptions, project func(*objectData) T,
) (items []T, prefixes []string, next string, err error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	bkt, err := m.bucketLocked(bucket)
	if err != nil {
		return nil, nil, "", err
	}

	page := pageObjects(bkt.objects, opts)

	for _, obj := range page.Items {
		items = append(items, project(obj))
	}

	return items, append([]string{}, page.Prefixes...), page.Next, nil
}

// pageObjects returns one page of objects and common prefixes in name order,
// counted together toward the limit. The page starts at the name in
// opts.PageToken, inclusive, and page.Next names the object after it.
func pageObjects(objects pagination.Ranger[*objectData], opts *driver.ListOptions) pagination.NamePage[*objectData] {
	limit := opts.MaxKeys
	if limit <= 0 {
		limit = defaultListLimit
	}

	return pagination.PageNames(objects,
		pagination.Names{Prefix: opts.Prefix, Delimiter: opts.Delimiter, From: opts.PageToken}, limit)
}
