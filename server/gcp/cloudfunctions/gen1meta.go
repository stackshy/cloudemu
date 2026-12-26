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
		MaxInstances:               cf.MaxInstances,
		MinInstances:               cf.MinInstances,
		VPCConnector:               cf.VPCConnector,
		VPCConnectorEgressSettings: cf.VPCConnectorEgressSettings,
	}

	if et := cf.EventTrigger; et != nil {
		m.EventTrigger = &sdrv.Gen1EventTrigger{
			EventType: et.EventType, Resource: et.Resource, Service: et.Service,
			FailurePolicy: (*sdrv.Gen1FailurePolicy)(et.FailurePolicy),
		}
	}

	return m
}

// checkGen1 lets a v1 call through unless it names a gen2 function, which the
// v1 API does not know. It writes the 404 and returns false for one.
func (h *Handler) checkGen1(w http.ResponseWriter, r *http.Request, p functionPath) bool {
	_, err := h.gcp.GetGen2Function(r.Context(), p.fullName())
	if cerrors.IsNotFound(err) {
		return true
	}

	if err == nil {
		err = cerrors.Newf(cerrors.NotFound, "function %s not found", p.name)
	}

	writeErr(w, err)

	return false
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
func paginate(total int, q url.Values) (page pageRange, nextToken string) {
	start := decodePageToken(q.Get("pageToken"))
	if start < 0 || start > total {
		start = 0
	}

	size := parsePageSize(q.Get("pageSize"))

	end := total
	if size > 0 && start+size < total {
		end = start + size
	}

	var next string
	if end < total {
		next = encodePageToken(end)
	}

	return pageRange{start: start, end: end}, next
}

func parsePageSize(s string) int {
	if s == "" {
		return 0
	}

	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0
	}

	return n
}

func encodePageToken(offset int) string {
	return base64.StdEncoding.EncodeToString([]byte(strconv.Itoa(offset)))
}

func decodePageToken(tok string) int {
	if tok == "" {
		return 0
	}

	raw, err := base64.StdEncoding.DecodeString(tok)
	if err != nil {
		return 0
	}

	n, err := strconv.Atoi(string(raw))
	if err != nil {
		return 0
	}

	return n
}
