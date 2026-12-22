package s3

import (
	"context"
	"encoding/base64"
	"maps"
	"slices"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// continuationPrefix tags a decoded continuation token, so that an arbitrary
// base64 string is not mistaken for one of ours.
const continuationPrefix = "after:"

// ListObjects returns one page of the bucket's keys and rolled-up common
// prefixes, in lexicographic order. The listing starts strictly after
// opts.StartAfter (the v1 marker and the v2 start-after), or after the position
// held by opts.PageToken, which takes precedence.
func (m *Mock) ListObjects(_ context.Context, bucket string, opts driver.ListOptions) (*driver.ListResult, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	after := opts.StartAfter

	if opts.PageToken != "" {
		key, err := decodeContinuation(opts.PageToken)
		if err != nil {
			return nil, err
		}

		after = key
	}

	allKeys := bkt.objects.Keys()
	slices.Sort(allKeys)

	dims := map[string]string{"BucketName": bucket}
	m.emitMetric("AllRequests", 1, "Count", dims)
	m.emitMetric("ListRequests", 1, "Count", dims)

	return listPage(bkt, allKeys, opts, after, m.opts.Clock.Now()), nil
}

// pageLimit is the most items one page may hold. S3 never returns more than
// 1000, whatever max-keys asks for.
func pageLimit(opts driver.ListOptions) int {
	if opts.MaxKeys > s3DefaultMaxKeys || (opts.MaxKeys <= 0 && !opts.MaxKeysSet) {
		return s3DefaultMaxKeys
	}

	return max(opts.MaxKeys, 0)
}

// rollUp returns the common prefix that key belongs to under the delimiter.
func rollUp(key string, opts driver.ListOptions) (string, bool) {
	if opts.Delimiter == "" {
		return "", false
	}

	idx := strings.Index(key[len(opts.Prefix):], opts.Delimiter)
	if idx < 0 {
		return "", false
	}

	return key[:len(opts.Prefix)+idx+len(opts.Delimiter)], true
}

// listPage fills one page from the sorted keys. Keys and common prefixes count
// jointly toward the limit, and a common prefix is listed only when it sorts
// after the resume position. A limit of zero is an empty, complete page.
func listPage(bkt *bucketMeta, keys []string, opts driver.ListOptions, after string, now time.Time) *driver.ListResult {
	res := &driver.ListResult{Objects: []driver.ObjectInfo{}, CommonPrefixes: []string{}}
	limit := pageLimit(opts)
	last, lastPrefix := "", ""

	for _, k := range keys {
		if limit == 0 {
			break
		}

		if !strings.HasPrefix(k, opts.Prefix) || k <= after {
			continue
		}

		prefix, grouped := rollUp(k, opts)
		if grouped && (prefix == lastPrefix || prefix <= after) {
			continue
		}

		obj, ok := bkt.objects.Get(k)
		if !ok {
			continue
		}

		if len(res.Objects)+len(res.CommonPrefixes) == limit {
			res.IsTruncated = true
			res.NextPageToken = encodeContinuation(last)

			break
		}

		if grouped {
			res.CommonPrefixes = append(res.CommonPrefixes, prefix)
			last, lastPrefix = prefix, prefix

			continue
		}

		res.Objects = append(res.Objects, listedObject(obj, now))
		last = k
	}

	return res
}

func listedObject(obj *s3Object, now time.Time) driver.ObjectInfo {
	info := driver.ObjectInfo{
		Key: obj.Key, Size: obj.Size, ContentType: obj.ContentType,
		ETag: obj.ETag, LastModified: obj.LastModified, Metadata: maps.Clone(obj.Metadata),
	}
	applyObjectSystemProps(&info, obj, now)

	return info
}

// The continuation token holds the last item returned, not an offset, so a
// listing stays correct when keys are deleted or added between pages.
func encodeContinuation(last string) string {
	return base64.StdEncoding.EncodeToString([]byte(continuationPrefix + last))
}

func decodeContinuation(token string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(token)
	if err != nil || !strings.HasPrefix(string(raw), continuationPrefix) {
		return "", cerrors.New(cerrors.InvalidArgument, "The continuation token provided is incorrect")
	}

	return strings.TrimPrefix(string(raw), continuationPrefix), nil
}

// ListObjectVersions returns one page of the version history: keys ascending,
// newest version first within a key, resuming after opts.KeyMarker and
// opts.VersionIDMarker. Versions, delete markers and common prefixes count
// jointly toward MaxKeys.
func (m *Mock) ListObjectVersions(_ context.Context, bucket string, opts driver.ListOptions) (*driver.VersionListResult, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	if opts.VersionIDMarker != "" && opts.KeyMarker == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "A version-id marker cannot be specified without a key marker.")
	}

	bkt.versionsMu.Lock()
	defer bkt.versionsMu.Unlock()

	page := versionPage{opts: opts, limit: pageLimit(opts), result: &driver.VersionListResult{}}

	for _, k := range versionedKeys(bkt) {
		if page.limit == 0 || page.result.IsTruncated {
			break
		}

		page.addKey(bkt, k)
	}

	return page.result, nil
}

// versionedKeys is the sorted union of keys with history and keys present only
// as current objects (written before versioning was enabled).
func versionedKeys(bkt *bucketMeta) []string {
	keys := bkt.objects.Keys()
	for k := range bkt.versions {
		keys = append(keys, k)
	}

	slices.Sort(keys)

	return slices.Compact(keys)
}

// versionPage accumulates one ListObjectVersions page.
type versionPage struct {
	opts       driver.ListOptions
	limit      int
	count      int
	lastPrefix string
	lastKey    string
	lastID     string
	result     *driver.VersionListResult
}

func (p *versionPage) addKey(bkt *bucketMeta, key string) {
	if !strings.HasPrefix(key, p.opts.Prefix) {
		return
	}

	if prefix, grouped := rollUp(key, p.opts); grouped {
		if prefix != p.lastPrefix && prefix > p.opts.KeyMarker && p.take(prefix, "") {
			p.lastPrefix = prefix
			p.result.CommonPrefixes = append(p.result.CommonPrefixes, prefix)
		}

		return
	}

	if key < p.opts.KeyMarker || (key == p.opts.KeyMarker && p.opts.VersionIDMarker == "") {
		return
	}

	versions := keyVersions(bkt, key)
	if key == p.opts.KeyMarker {
		versions = versionsAfter(versions, p.opts.VersionIDMarker)
	}

	for i := range versions {
		if !p.take(key, versions[i].VersionID) {
			return
		}

		p.result.Versions = append(p.result.Versions, versions[i])
	}
}

// take reserves room for one more item, marking the page truncated when full.
func (p *versionPage) take(key, versionID string) bool {
	if p.count == p.limit {
		p.result.IsTruncated = true
		p.result.NextKeyMarker = p.lastKey
		p.result.NextVersionIDMarker = p.lastID

		return false
	}

	p.count++
	p.lastKey, p.lastID = key, versionID

	return true
}

// keyVersions lists a key's versions newest first. A key with no history is
// its current object, reported as the "null" version.
func keyVersions(bkt *bucketMeta, key string) []driver.ObjectVersion {
	chain := bkt.versions[key]
	if len(chain) == 0 {
		obj, ok := bkt.objects.Get(key)
		if !ok {
			return nil
		}

		return []driver.ObjectVersion{{
			Key: key, VersionID: nullVersionID, IsLatest: true,
			Size: obj.Size, ETag: obj.ETag,
			ContentType: obj.ContentType, LastModified: obj.LastModified,
			StorageClass: obj.SystemProps.StorageClass,
		}}
	}

	versions := make([]driver.ObjectVersion, 0, len(chain))

	for i := len(chain) - 1; i >= 0; i-- {
		v := chain[i]
		versions = append(versions, driver.ObjectVersion{
			Key: key, VersionID: v.versionID, IsLatest: i == len(chain)-1,
			DeleteMarker: v.deleteMarker, Size: v.size, ETag: v.etag,
			ContentType: v.contentType, LastModified: v.lastModified,
			StorageClass: v.systemProps.StorageClass,
		})
	}

	return versions
}

// versionsAfter drops the versions up to and including the marker. The marker
// version may have been deleted since the previous page (emptying a bucket does
// exactly that); version IDs ascend with age, so the older ones are those that
// sort below it.
func versionsAfter(versions []driver.ObjectVersion, marker string) []driver.ObjectVersion {
	for i := range versions {
		if versions[i].VersionID == marker {
			return versions[i+1:]
		}
	}

	if marker == nullVersionID {
		return versions
	}

	return slices.DeleteFunc(versions, func(v driver.ObjectVersion) bool {
		return v.VersionID != nullVersionID && v.VersionID >= marker
	})
}
