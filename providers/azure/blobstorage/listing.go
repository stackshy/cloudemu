package blobstorage

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// ListObjects lists blobs in a container with optional prefix/delimiter filtering.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) ListObjects(ctx context.Context, bucket string, opts driver.ListOptions) (*driver.ListResult, error) {
	ctr, ok := m.containers.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "container %q not found", bucket)
	}

	res, err := listPage(ctr.objects, &opts)
	if err != nil {
		return nil, err
	}

	m.emitMetric(ctx, bucket, map[string]float64{metricTransactions: 1})

	return res, nil
}

// listPage returns one page of blobs and common prefixes in name order. Both
// count toward maxresults. The marker holds the last item of the page, so a
// blob added or deleted between pages does not shift the next one.
func listPage(blobs pagination.Ranger[*blobObject], opts *driver.ListOptions) (*driver.ListResult, error) {
	after, err := pagination.DecodeKey(opts.PageToken)
	if err != nil {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "invalid page token: %v", err)
	}

	limit := opts.MaxKeys
	if limit <= 0 {
		limit = blobDefaultMaxKeys
	}

	page := pagination.PageNames(blobs, pagination.Names{Prefix: opts.Prefix, Delimiter: opts.Delimiter, After: after}, limit)
	res := &driver.ListResult{CommonPrefixes: page.Prefixes}

	for _, obj := range page.Items {
		res.Objects = append(res.Objects, objectInfo(obj))
	}

	if page.Next != "" {
		res.IsTruncated = true
		res.NextPageToken = pagination.EncodeKey(page.Last)
	}

	return res, nil
}
