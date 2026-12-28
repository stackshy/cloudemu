package blobstorage

import (
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurestorage"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// leaseContainer handles PUT /{container}?restype=container&comp=lease (Lease
// Container), dispatching on x-ms-lease-action. See
// https://learn.microsoft.com/en-us/rest/api/storageservices/lease-container.
func (h *Handler) leaseContainer(w http.ResponseWriter, r *http.Request, container string) {
	ls, ok := h.bucket.(storagedriver.AzureLeases)
	if !ok {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "container leases not supported"))
		return
	}

	var (
		result *storagedriver.BlobLeaseResult
		status = http.StatusOK
		err    error
	)

	ctx := r.Context()
	leaseID := r.Header.Get("X-Ms-Lease-Id")
	proposed := r.Header.Get("X-Ms-Proposed-Lease-Id")

	switch strings.ToLower(r.Header.Get("X-Ms-Lease-Action")) {
	case leaseActionAcquire:
		duration, ok := leaseDuration(w, r)
		if !ok {
			return
		}

		status = http.StatusCreated
		result, err = ls.AcquireContainerLease(ctx, container, duration, proposed)
	case leaseActionRenew:
		result, err = ls.RenewContainerLease(ctx, container, leaseID)
	case leaseActionChange:
		result, err = ls.ChangeContainerLease(ctx, container, leaseID, proposed)
	case leaseActionRelease:
		result, err = ls.ReleaseContainerLease(ctx, container, leaseID)
	case leaseActionBreak:
		h.breakContainerLease(w, r, ls, container)
		return
	default:
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonInvalidHeaderValue, "missing or invalid x-ms-lease-action"))
		return
	}

	if err != nil {
		h.writeBlobErr(w, r, container, err)
		return
	}

	if result.LeaseID != "" {
		w.Header().Set("X-Ms-Lease-Id", result.LeaseID)
	}

	h.writeContainerETag(w, r, container)
	w.WriteHeader(status)
}

func (h *Handler) breakContainerLease(w http.ResponseWriter, r *http.Request, ls storagedriver.AzureLeases, container string) {
	period, ok := breakPeriod(w, r)
	if !ok {
		return
	}

	leaseTime, err := ls.BreakContainerLease(r.Context(), container, period)
	if err != nil {
		h.writeBlobErr(w, r, container, err)
		return
	}

	w.Header().Set("X-Ms-Lease-Time", strconv.FormatInt(int64(leaseTime), 10))
	h.writeContainerETag(w, r, container)
	w.WriteHeader(http.StatusAccepted)
}

// leaseDuration parses x-ms-lease-duration for an acquire. A missing value is
// 400 MissingRequiredHeader and a non-integer 400 InvalidHeaderValue; the
// range (-1 or 15-60) is the provider's rule.
func leaseDuration(w http.ResponseWriter, r *http.Request) (int32, bool) {
	v := r.Header.Get("X-Ms-Lease-Duration")
	if v == "" {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonMissingRequiredHeader,
			"x-ms-lease-duration is required for acquire"))
		return 0, false
	}

	n, err := strconv.ParseInt(v, 10, 32)
	if err != nil {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonInvalidHeaderValue, "invalid x-ms-lease-duration"))
		return 0, false
	}

	return int32(n), true
}

// breakPeriod parses the optional x-ms-lease-break-period (nil when absent).
func breakPeriod(w http.ResponseWriter, r *http.Request) (*int32, bool) {
	v := r.Header.Get("X-Ms-Lease-Break-Period")
	if v == "" {
		return nil, true
	}

	n, err := strconv.ParseInt(v, 10, 32)
	if err != nil {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonInvalidHeaderValue, "invalid x-ms-lease-break-period"))
		return nil, false
	}

	p := int32(n)

	return &p, true
}

// checkContainerLease validates a container operation's x-ms-lease-id,
// writing the 412 and returning true when the request must stop. requireID is
// true for Delete Container.
func (h *Handler) checkContainerLease(w http.ResponseWriter, r *http.Request, container string, requireID bool) bool {
	ls, ok := h.bucket.(storagedriver.AzureLeases)
	if !ok {
		return false
	}

	err := ls.CheckContainerLease(r.Context(), container, r.Header.Get("X-Ms-Lease-Id"), requireID)
	if err != nil {
		h.writeBlobErr(w, r, container, err)
		return true
	}

	return false
}

// writeContainerETag sets the container's ETag and Last-Modified headers.
func (h *Handler) writeContainerETag(w http.ResponseWriter, r *http.Request, container string) {
	created, _ := h.containerCreatedAt(r, container)
	w.Header().Set("ETag", containerETag(container, created))
	setIfNonEmpty(w, "Last-Modified", httpDate(created))
}

// writeLeaseHeaders emits x-ms-lease-status/state/duration on Get Blob and Get
// Blob Properties (blob != "") or Get Container Properties (blob == "").
func (h *Handler) writeLeaseHeaders(w http.ResponseWriter, r *http.Request, container, blob string) {
	props, ok := h.leaseProps(r, container, blob)
	if !ok {
		return
	}

	w.Header().Set("X-Ms-Lease-Status", props.Status)
	w.Header().Set("X-Ms-Lease-State", props.State)
	setIfNonEmpty(w, "X-Ms-Lease-Duration", props.Duration)
}

func (h *Handler) leaseProps(r *http.Request, container, blob string) (storagedriver.LeaseProperties, bool) {
	ls, ok := h.bucket.(storagedriver.AzureLeases)
	if !ok {
		return storagedriver.LeaseProperties{}, false
	}

	var (
		props storagedriver.LeaseProperties
		err   error
	)

	if blob == "" {
		props, err = ls.ContainerLease(r.Context(), container)
	} else {
		props, err = ls.BlobLease(r.Context(), container, blob)
	}

	return props, err == nil
}

// fillBlobLeases sets the lease elements of each listed live blob.
func (h *Handler) fillBlobLeases(r *http.Request, container string, blobs []blobXML) {
	for i := range blobs {
		if props, ok := h.leaseProps(r, container, blobs[i].Name); ok {
			blobs[i].Properties.LeaseStatus = props.Status
			blobs[i].Properties.LeaseState = props.State
			blobs[i].Properties.LeaseDuration = props.Duration
		}
	}
}

// x-ms-blob-public-access levels; an empty value means private.
const (
	publicAccessContainer = "container"
	publicAccessBlob      = "blob"
)

// validPublicAccess reports whether v is a legal x-ms-blob-public-access
// value: empty (private), "container" or "blob".
func validPublicAccess(v string) bool {
	switch v {
	case "", publicAccessContainer, publicAccessBlob:
		return true
	default:
		return false
	}
}
