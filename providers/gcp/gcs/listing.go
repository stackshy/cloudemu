package gcs

import (
	"cmp"
	"context"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
	"github.com/stackshy/cloudemu/v2/services/storage/storageengine"
)

// ListObjects lists the live objects of a bucket, one page at a time.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) ListObjects(ctx context.Context, bucket string, opts driver.ListOptions) (*driver.ListResult, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	res, err := listPage(bkt.objects, &opts)
	if err != nil {
		return nil, err
	}

	m.emitMetric(ctx, "api/request_count", 1, map[string]string{dimBucketName: bucket})

	return res, nil
}

// listPage returns one page of live objects and common prefixes in name
// order. Both count toward maxResults. The page token holds the last item of
// the page, so an object added or deleted between pages does not shift the
// next one.
func listPage(objects pagination.Ranger[*gcsObject], opts *driver.ListOptions) (*driver.ListResult, error) {
	after, err := pagination.DecodeKey(opts.PageToken)
	if err != nil {
		return nil, badPageToken(err)
	}

	page := pagination.PageNames(objects,
		pagination.Names{Prefix: opts.Prefix, Delimiter: opts.Delimiter, After: after}, pageLimit(opts))
	res := &driver.ListResult{CommonPrefixes: page.Prefixes}

	for _, obj := range page.Items {
		res.Objects = append(res.Objects, toInfo(obj))
	}

	if page.Next != "" {
		res.IsTruncated = true
		res.NextPageToken = pagination.EncodeKey(page.Last)
	}

	return res, nil
}

func pageLimit(opts *driver.ListOptions) int {
	if opts.MaxKeys <= 0 {
		return gcsDefaultMaxKeys
	}

	return opts.MaxKeys
}

func badPageToken(err error) error {
	return cerrors.Newf(cerrors.InvalidArgument, "invalid page token: %v", err)
}

// ListObjectGenerations returns every generation (current + archived) of the
// objects matching opts, for a versions=true listing. It takes the record
// lock, so a generation on its way from live to noncurrent is listed exactly
// once.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) ListObjectGenerations(_ context.Context, bucket string, opts driver.ListOptions) (*driver.ListResult, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	unlock := m.lockWrites(bkt.Name)
	defer unlock()

	names := pagination.MergedKeys[[]*gcsObject, *gcsObject]{A: bkt.versions, B: bkt.objects}

	return listGenerations(names, &opts, func(key string) []*gcsObject {
		archived, _ := bkt.versions.Get(key)
		all := slices.Clone(archived)

		if cur, ok := bkt.objects.Get(key); ok {
			all = append(all, cur)
		}

		return all
	})
}

// ListSoftDeletedGCS lists the bucket's soft-deleted generations.
func (m *Mock) ListSoftDeletedGCS(ctx context.Context, bucket string, opts *driver.ListOptions) (*driver.ListResult, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	unlock := m.lockWrites(bkt.Name)
	gone := m.purgeExpired(bkt)

	unlock()

	storageengine.Retire(ctx, m.opts.StorageEngine, gone...)

	return listGenerations(bkt.softDeleted, opts, func(key string) []*gcsObject {
		chain, _ := bkt.softDeleted.Get(key)

		return slices.Clone(chain)
	})
}

// listGenerations returns one page of the generations of the objects in
// names, ordered by name and generation. generations returns a copy of those
// of one name.
func listGenerations[V any](
	names pagination.Ranger[V], opts *driver.ListOptions, generations func(key string) []*gcsObject,
) (*driver.ListResult, error) {
	name, after, err := decodePosition(opts.PageToken)
	if err != nil {
		return nil, err
	}

	// A page that ended with a common prefix goes on after it, one that ended
	// with a generation goes on in the same name.
	sel := pagination.Names{Prefix: opts.Prefix, Delimiter: opts.Delimiter, From: name}
	if after == commonPrefixPosition {
		sel.After, sel.From = name, ""
	}

	res, limit, last := &driver.ListResult{}, pageLimit(opts), ""

	room := func(position string) bool {
		if len(res.Objects)+len(res.CommonPrefixes) == limit {
			res.IsTruncated, res.NextPageToken = true, pagination.EncodeKey(last)

			return false
		}

		last = position

		return true
	}

	pagination.WalkNames(names, sel, func(n pagination.Name[V]) bool {
		if n.CommonPrefix != "" {
			if !room(commonPrefixPosition + n.CommonPrefix) {
				return false
			}

			res.CommonPrefixes = append(res.CommonPrefixes, n.CommonPrefix)

			return true
		}

		all := generations(n.Key)
		slices.SortFunc(all, func(a, b *gcsObject) int { return cmp.Compare(a.Generation, b.Generation) })

		for _, o := range all {
			generation := pagination.IntPosition(o.Generation)
			if n.Key == name && generation <= after {
				continue
			}

			if !room(generation + n.Key) {
				return false
			}

			res.Objects = append(res.Objects, toInfo(o))
		}

		return true
	})

	return res, nil
}

// commonPrefixPosition stands for the generation of a common prefix in a page
// token; no generation is 0.
var commonPrefixPosition = pagination.IntPosition(0) //nolint:gochecknoglobals // a constant

// decodePosition splits the token of a generation listing into the last name
// of the page before and the position of its generation.
func decodePosition(token string) (name, generation string, err error) {
	raw, err := pagination.DecodeKey(token)
	if err != nil {
		return "", "", badPageToken(err)
	}

	if raw == "" {
		return "", "", nil
	}

	n := len(commonPrefixPosition)
	if len(raw) <= n {
		return "", "", badPageToken(cerrors.New(cerrors.InvalidArgument, "it names no object"))
	}

	return raw[n:], raw[:n], nil
}
