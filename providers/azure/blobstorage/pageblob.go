package blobstorage

import (
	"context"
	"maps"
	"net/http"
	"sort"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const (
	// blobTypePage is the Azure page-blob type.
	blobTypePage = "PageBlob"
	// pageSize is the fixed Azure page-blob page size, in bytes. Page blobs are
	// created at a size that is a multiple of it and every Put Page / Clear Page
	// range must be aligned to it.
	pageSize = 512
	// maxPageBlobBytes is Azure's documented page-blob ceiling (8 TiB). A caller
	// controls the requested size via x-ms-blob-content-length, so bound it before
	// building the zeroed content: a valid page blob stays far under this.
	maxPageBlobBytes int64 = 8 << 40
)

// Compile-time check that Mock satisfies the optional AzurePageBlob capability
// the blob wire handler reaches by type assertion.
var _ driver.AzurePageBlob = (*Mock)(nil)

// CreatePageBlob creates an empty page blob of size bytes, all pages zeroed.
func (m *Mock) CreatePageBlob(
	_ context.Context, container, blob string, size int64, props *driver.BlobProperties, metadata map[string]string,
) (*driver.ObjectInfo, error) {
	ctr, ok := m.containers.Get(container)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "container %q not found", container)
	}

	// Immutable storage (WORM): re-creating a page blob over a protected key
	// would replace its content with zero bytes: block it. A fresh key passes.
	if err := m.enforceImmutable(ctr, blob); err != nil {
		return nil, err
	}

	if size < 0 || size%pageSize != 0 {
		return nil, &driver.BlobOpError{
			Status: http.StatusBadRequest, Code: codeInvalidHeaderValue,
			Message: "x-ms-blob-content-length must be a non-negative multiple of 512",
		}
	}

	// Reject an oversized request before building the zeroed content, so a caller
	// cannot drive an unbounded allocation with a huge content-length header.
	if size > maxPageBlobBytes {
		return nil, &driver.BlobOpError{
			Status: http.StatusBadRequest, Code: codeInvalidHeaderValue,
			Message: "x-ms-blob-content-length exceeds the maximum page-blob size",
		}
	}

	contentType := octetStream
	if props != nil && props.ContentType != "" {
		contentType = props.ContentType
	}

	obj := &blobObject{
		Key: blob, Data: memstore.Body{}.Zero(0, size), Size: size, ContentType: contentType,
		LastModified: m.opts.Clock.Now().UTC().Format(blobTimeFormat),
		Metadata:     maps.Clone(metadata), BlobType: blobTypePage,
		pages: make(map[int64]bool),
	}

	if props != nil {
		obj.ContentEncoding = props.ContentEncoding
		obj.ContentLanguage = props.ContentLanguage
		obj.ContentDisposition = props.ContentDisposition
		obj.CacheControl = props.CacheControl
	}

	obj.ETag = computeBlobETag(obj)

	m.carryOverLease(ctr, blob, obj)
	m.recordVersion(ctr, obj)
	ctr.objects.Set(blob, obj)

	info := objectInfo(obj)

	return &info, nil
}

// PutPage writes data over the inclusive byte range [start,end] of a page blob.
func (m *Mock) PutPage(
	_ context.Context, container, blob string, start, end int64, data []byte,
) (*driver.ObjectInfo, error) {
	return m.writePages(container, blob, start, end, int64(len(data)), func(obj *blobObject) error {
		if int64(len(data)) != end-start+1 {
			return &driver.BlobOpError{
				Status: http.StatusBadRequest, Code: codeInvalidHeaderValue,
				Message: "Content-Length does not match the x-ms-range span",
			}
		}

		obj.Data = obj.Data.WriteAt(data, start)
		setPages(obj, start, end, true)

		return nil
	})
}

// ClearPage zeroes the inclusive byte range [start,end] of a page blob.
func (m *Mock) ClearPage(_ context.Context, container, blob string, start, end int64) (*driver.ObjectInfo, error) {
	return m.writePages(container, blob, start, end, 0, func(obj *blobObject) error {
		obj.Data = obj.Data.Zero(start, end-start+1)
		setPages(obj, start, end, false)

		return nil
	})
}

// writePages runs a Put Page or Clear Page edit on the inclusive range
// [start,end] of a page blob. It stamps the
// blob's last-modified and ETag, records a version and emits a transaction
// metric.
func (m *Mock) writePages(
	container, blob string, start, end, ingress int64, edit func(obj *blobObject) error,
) (*driver.ObjectInfo, error) {
	var out driver.ObjectInfo

	err := m.mutateBlob(container, blob, func(ctr *containerMeta, obj *blobObject) error {
		if err := m.pageBlob(obj); err != nil {
			return err
		}

		// Immutable storage (WORM): changing pages of a protected blob is blocked.
		if err := immutabilityBlock(obj, m.opts.Clock.Now().UTC()); err != nil {
			return err
		}

		if err := validatePageRange(start, end, obj.Size); err != nil {
			return err
		}

		if err := edit(obj); err != nil {
			return err
		}

		obj.LastModified = m.opts.Clock.Now().UTC().Format(blobTimeFormat)
		obj.ETag = computeBlobETag(obj)

		m.recordVersion(ctr, obj)

		out = objectInfo(obj)

		return nil
	})
	if err != nil {
		return nil, err
	}

	m.emitMetric(container, map[string]float64{metricTransactions: 1, metricIngress: float64(ingress)})

	return &out, nil
}

// GetPageRanges returns the page blob's written ranges (ordered, coalesced) and
// its total size.
func (m *Mock) GetPageRanges(_ context.Context, container, blob string) ([]driver.PageRange, int64, error) {
	obj, err := m.getBlobObject(container, blob)
	if err != nil {
		return nil, 0, err
	}

	if err := m.pageBlob(obj); err != nil {
		return nil, 0, err
	}

	return coalescePages(obj.pages), obj.Size, nil
}

// pageBlob is the 409 InvalidBlobType a page operation gets on a blob
// that is not a page blob.
func (*Mock) pageBlob(obj *blobObject) error {
	if obj.BlobType != blobTypePage {
		return &driver.BlobOpError{
			Status: http.StatusConflict, Code: codeInvalidBlobType,
			Message: msgInvalidBlobType,
		}
	}

	return nil
}

// validatePageRange enforces the Azure page-range rules: start/end aligned to
// the 512-byte page boundary and the whole range inside the blob.
func validatePageRange(start, end, size int64) error {
	if start < 0 || end < start || start%pageSize != 0 || (end+1)%pageSize != 0 || end >= size {
		return &driver.BlobOpError{
			Status: http.StatusRequestedRangeNotSatisfiable, Code: "InvalidPageRange",
			Message: "The page range specified is invalid.",
		}
	}

	return nil
}

// setPages marks (or clears) every page index covered by the inclusive byte
// range [start,end] in obj.pages. obj is the caller's private copy.
func setPages(obj *blobObject, start, end int64, written bool) {
	for page := start / pageSize; page <= end/pageSize; page++ {
		if written {
			obj.pages[page] = true
		} else {
			delete(obj.pages, page)
		}
	}
}

// coalescePages turns the set of written page indices into contiguous byte
// ranges ordered by Start, merging adjacent pages into a single range.
func coalescePages(pages map[int64]bool) []driver.PageRange {
	if len(pages) == 0 {
		return nil
	}

	idx := make([]int64, 0, len(pages))
	for page := range pages {
		idx = append(idx, page)
	}

	sort.Slice(idx, func(i, j int) bool { return idx[i] < idx[j] })

	var ranges []driver.PageRange

	runStart, prev := idx[0], idx[0]
	for _, page := range idx[1:] {
		if page == prev+1 {
			prev = page
			continue
		}

		ranges = append(ranges, driver.PageRange{Start: runStart * pageSize, End: (prev+1)*pageSize - 1})
		runStart, prev = page, page
	}

	ranges = append(ranges, driver.PageRange{Start: runStart * pageSize, End: (prev+1)*pageSize - 1})

	return ranges
}
