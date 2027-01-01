package cloudfunctions

import (
	"encoding/base64"
	"net/http"
	"net/url"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	sdrv "github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// metadata is what a v1 create or patch body says about a function besides the
// portable fields.
func (cf *cloudFunction) metadata() sdrv.Gen1Metadata {
	m := sdrv.Gen1Metadata{
		ServiceAccountEmail:        cf.ServiceAccountEmail,
		IngressSettings:            cf.IngressSettings,
		DockerRegistry:             cf.DockerRegistry,
		Description:                cf.Description,
		SourceRepository:           (*sdrv.Gen1SourceRepository)(cf.SourceRepository),
		SourceArchiveURL:           cf.SourceArchiveURL,
		SourceUploadURL:            cf.SourceUploadURL,
		MaxInstances:               int(cf.MaxInstances),
		MinInstances:               int(cf.MinInstances),
		VPCConnector:               cf.VPCConnector,
		VPCConnectorEgressSettings: cf.VPCConnectorEgressSettings,
		// The portable function keeps whole seconds, the metadata the fraction too.
		Timeout: cf.Timeout,
	}

	if et := cf.EventTrigger; et != nil {
		m.EventTrigger = &sdrv.Gen1EventTrigger{
			EventType: et.EventType, Resource: et.Resource, Service: et.Service,
		}

		if fp := et.FailurePolicy; fp != nil {
			m.EventTrigger.FailurePolicy = &sdrv.Gen1FailurePolicy{}
			if fp.Retry != nil {
				m.EventTrigger.FailurePolicy.Retry = *fp.Retry
			}
		}
	}

	return m
}

// checkGen1 lets a v1 call through unless it names a gen2 function, which the
// v1 API does not know. It writes the 404 and returns false for one.
func (h *Handler) checkGen1(w http.ResponseWriter, r *http.Request, p functionPath) bool {
	if err := h.gcp.CheckGen1Name(r.Context(), p.fullName()); err != nil {
		writeErr(w, err)
		return false
	}

	return true
}

// pageRange is a half-open [start, end) slice of a sorted result set.
type pageRange struct {
	start int
	end   int
}

// paginate resolves the pageSize/pageToken query parameters against a result set
// of length total, returning the slice to serve and the nextPageToken to
// advertise (empty when the page is the last). The token is the base64-encoded
// next offset, matching the opaque-cursor contract real clients expect.
// Invalid pageToken or negative/non-int32 pageSize values return an
// InvalidArgument error per AIP-158.
func paginate(total int, q url.Values) (page pageRange, nextToken string, err error) {
	start, err := decodePageToken(q.Get("pageToken"))
	if err != nil {
		return pageRange{}, "", err
	}

	if start > total {
		start = total
	}

	size, err := parsePageSize(q.Get("pageSize"))
	if err != nil {
		return pageRange{}, "", err
	}

	end := total
	if size > 0 && start+size < total {
		end = start + size
	}

	var next string
	if end < total {
		next = encodePageToken(end)
	}

	return pageRange{start: start, end: end}, next, nil
}

const pageSizeBitSize = 32

func parsePageSize(s string) (int, error) {
	if s == "" {
		return 0, nil
	}

	n, err := strconv.ParseInt(s, 10, pageSizeBitSize)
	if err != nil {
		return 0, cerrors.Newf(cerrors.InvalidArgument, "page_size: invalid value %q; must be a non-negative 32-bit integer.", s)
	}

	if n < 0 {
		return 0, cerrors.Newf(cerrors.InvalidArgument, "page_size: must not be negative, got %d.", n)
	}

	return int(n), nil
}

func encodePageToken(offset int) string {
	return base64.StdEncoding.EncodeToString([]byte(strconv.Itoa(offset)))
}

func decodePageToken(tok string) (int, error) {
	if tok == "" {
		return 0, nil
	}

	raw, err := base64.StdEncoding.DecodeString(tok)
	if err != nil {
		return 0, cerrors.Newf(cerrors.InvalidArgument, "page_token: invalid value %q.", tok)
	}

	n, err := strconv.Atoi(string(raw))
	if err != nil || n < 0 {
		return 0, cerrors.Newf(cerrors.InvalidArgument, "page_token: invalid value %q.", tok)
	}

	return n, nil
}
