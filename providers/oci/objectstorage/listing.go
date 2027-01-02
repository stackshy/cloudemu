package objectstorage

import (
	"context"
	"slices"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// ListObjects lists the bucket's objects. As in OCI, a page token is the name
// of the object the page starts with: any name works, whether or not an
// object has it.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) ListObjects(ctx context.Context, bucket string, opts driver.ListOptions) (*driver.ListResult, error) {
	items, prefixes, next, err := listPage(m, bucket, &opts, infoOf)
	if err != nil {
		return nil, err
	}

	m.emitMetric(ctx, "ListRequests", 1, "Count", bucket)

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
// checkDelimiter refuses a delimiter OCI does not support: only '/' is a
// supported delimiter character at this time.
func checkDelimiter(opts *driver.ListOptions) error {
	if opts.Delimiter != "" && opts.Delimiter != "/" {
		return cerrors.Newf(cerrors.InvalidArgument,
			"only '/' is a supported delimiter character, got %q", opts.Delimiter)
	}

	return nil
}

func listPage[T any](
	m *Mock, bucket string, opts *driver.ListOptions, project func(*objectData) T,
) (items []T, prefixes []string, next string, err error) {
	if err := checkDelimiter(opts); err != nil {
		return nil, nil, "", err
	}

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
// counted together toward the limit. PageToken is inclusive, StartAfter
// is exclusive, and page.Next names the first object of the next page.
func pageObjects(objects pagination.Ranger[*objectData], opts *driver.ListOptions) pagination.NamePage[*objectData] {
	limit := opts.MaxKeys
	if limit <= 0 {
		limit = defaultListLimit
	}

	return pagination.PageNames(objects,
		pagination.Names{
			Prefix: opts.Prefix, Delimiter: opts.Delimiter,
			From: opts.PageToken, After: opts.StartAfter,
		}, limit)
}

// positionSeparator stands between a version id and its place in the chain in
// a version marker.
const positionSeparator = "@"

// ListObjectVersions returns one page of the versions and delete markers
// matching opts: names ascending, newest first within each name. As in
// ListObjects, opts.PageToken is the name the listing starts with, inclusive.
// The next page resumes after opts.KeyMarker and opts.VersionIDMarker, which
// are the markers of the page before. Versions and common prefixes count
// together toward the limit.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) ListObjectVersions(
	_ context.Context, bucket string, opts driver.ListOptions,
) (*driver.VersionListResult, error) {
	if err := checkDelimiter(&opts); err != nil {
		return nil, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	bkt, err := m.bucketLocked(bucket)
	if err != nil {
		return nil, err
	}

	page := versionPage{bkt: bkt, opts: &opts, limit: opts.MaxKeys, result: &driver.VersionListResult{}}
	if page.limit <= 0 {
		page.limit = defaultListLimit
	}

	sel := pagination.Names{Prefix: opts.Prefix, Delimiter: opts.Delimiter, From: opts.PageToken}

	if opts.VersionIDMarker == "" {
		sel.After = opts.KeyMarker
	} else {
		sel.From = max(sel.From, opts.KeyMarker)

		if page.resume, err = resumeIndex(chainOf(bkt, opts.KeyMarker), opts.VersionIDMarker); err != nil {
			return nil, err
		}
	}

	// A name written while versioning was off has no history, only its
	// current object.
	names := pagination.MergedKeys[[]*objectVersion, *objectData]{A: bkt.versions, B: bkt.objects}

	pagination.WalkNames(names, sel, page.add)

	if !page.result.IsTruncated {
		page.result.NextKeyMarker, page.result.NextVersionIDMarker = "", ""
	}

	return page.result, nil
}

// versionPage accumulates one ListObjectVersions page. Its methods run with
// mu held.
type versionPage struct {
	bkt    *bucketData
	opts   *driver.ListOptions
	limit  int
	resume int // how many of the marker name's versions are still to list
	count  int
	result *driver.VersionListResult
}

// add takes one name or common prefix and reports whether the page goes on.
func (p *versionPage) add(n pagination.Name[struct{}]) bool {
	if n.CommonPrefix != "" {
		if p.take(n.CommonPrefix, "") {
			p.result.CommonPrefixes = append(p.result.CommonPrefixes, n.CommonPrefix)
		}

		return !p.result.IsTruncated
	}

	versions := versionsOfLocked(p.bkt, n.Key)
	if p.opts.VersionIDMarker != "" && n.Key == p.opts.KeyMarker {
		versions = versions[len(versions)-min(p.resume, len(versions)):]
	}

	for i := range versions {
		if !p.take(n.Key, versionMarker(versions[i].VersionID, len(versions)-1-i)) {
			return false
		}

		p.result.Versions = append(p.result.Versions, versions[i])
	}

	return true
}

// take reserves room for one more item. On a full page it marks the page cut,
// with the markers of the last item taken.
func (p *versionPage) take(key, marker string) bool {
	if p.count == p.limit {
		p.result.IsTruncated = true

		return false
	}

	p.count++
	p.result.NextKeyMarker, p.result.NextVersionIDMarker = key, marker

	return true
}

// versionMarker names a version and how many older ones its name has. The
// number places the next page when the version is deleted between two pages:
// version ids are random, so the id alone would say nothing then.
func versionMarker(versionID string, older int) string {
	return versionID + positionSeparator + strconv.Itoa(older)
}

// resumeIndex returns how many versions of a chain are older than marker. The
// smaller of the recorded number and the version's place now is right when
// versions were deleted, or the null version was written again, in between.
func resumeIndex(chain []*objectVersion, marker string) (int, error) {
	id, count, _ := strings.Cut(marker, positionSeparator)

	older, err := strconv.Atoi(count)
	if err != nil || older < 0 {
		return 0, cerrors.New(cerrors.InvalidArgument, "the version marker is not valid")
	}

	if i := slices.IndexFunc(chain, func(v *objectVersion) bool { return v.versionID == id }); i >= 0 {
		older = min(older, i)
	}

	return older, nil
}
