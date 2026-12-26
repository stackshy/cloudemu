package lambda

import (
	"bytes"
	"encoding/xml"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/sigv4"
	sdrv "github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// Content.Location of a layer version is a presigned S3 URL on AWS. Here it
// has the same form on the emulator's own endpoint:
//
//	/snapshots/{account}/{layer}/{version}?X-Amz-Credential=...&X-Amz-Signature=...
//
// Its credential scope names the layer's region, which routes the request to
// that region's backend, and Lambda instead of S3, which keeps it apart from a
// presigned URL to an object of a bucket named "snapshots".
const (
	layerLocationPrefix   = "/snapshots/"
	layerLocationTemplate = layerLocationPrefix + "{account}/{layer}/{version}"
	layerLocationParts    = 3 // account, layer, version

	paramAlgorithm     = "X-Amz-Algorithm"
	paramCredential    = "X-Amz-Credential"
	paramDate          = "X-Amz-Date"
	paramExpires       = "X-Amz-Expires"
	paramSignedHeaders = "X-Amz-SignedHeaders"
	paramSignature     = "X-Amz-Signature"

	amzDateFormat = "20060102T150405Z"
)

// layerLocationURL is loc as a URL on the endpoint the caller used, or "" for
// a driver that signs no links.
func layerLocationURL(r *http.Request, loc *sdrv.LayerLocation) string {
	if loc.Signature == "" {
		return ""
	}

	date := loc.SignedAt.UTC().Format(amzDateFormat)
	day, _, _ := strings.Cut(date, "T")

	u := url.URL{
		Scheme: wire.RequestScheme(r),
		Host:   r.Host,
		Path:   layerLocationPrefix + loc.AccountID + "/" + loc.Name + "/" + strconv.Itoa(loc.Version),
		RawQuery: url.Values{
			paramAlgorithm:     {"AWS4-HMAC-SHA256"},
			paramCredential:    {strings.Join([]string{"cloudemu", day, loc.Region, serviceName, "aws4_request"}, "/")},
			paramDate:          {date},
			paramExpires:       {strconv.FormatInt(int64(loc.Expires/time.Second), 10)},
			paramSignedHeaders: {"host"},
			paramSignature:     {loc.Signature},
		}.Encode(),
	}

	return u.String()
}

// layerLocationPath splits the path of a layer link into account, layer and
// version. ok is false when r is not a layer link.
func layerLocationPath(r *http.Request) (parts []string, ok bool) {
	rest, found := strings.CutPrefix(r.URL.Path, layerLocationPrefix)
	if !found {
		return nil, false
	}

	parts = strings.Split(rest, "/")

	return parts, len(parts) == layerLocationParts && r.URL.Query().Has(paramCredential) && sigv4.Service(r) == serviceName
}

// parseLayerLocation reads the link back. A part that does not parse stays
// zero, so the signature no longer matches.
func parseLayerLocation(r *http.Request, parts []string) sdrv.LayerLocation {
	q := r.URL.Query()
	version, _ := strconv.Atoi(parts[2])
	signedAt, _ := time.Parse(amzDateFormat, q.Get(paramDate))
	expires, _ := strconv.Atoi(q.Get(paramExpires))

	return sdrv.LayerLocation{
		AccountID: parts[0], Region: sigv4.Region(r), Name: parts[1], Version: version,
		SignedAt: signedAt, Expires: time.Duration(expires) * time.Second, Signature: q.Get(paramSignature),
	}
}

// serveLayerLocation serves GET and HEAD of a layer link: the zip, or an S3
// error.
func (h *Handler) serveLayerLocation(w http.ResponseWriter, r *http.Request, op opID, a *opArgs) {
	locations, ok := h.fn.(sdrv.LayerLocations)
	if !ok {
		writeS3Error(w, http.StatusNotImplemented, "NotImplemented", "layer downloads not supported")
		return
	}

	// The method is part of what S3 signs.
	if op == opUnknown {
		writeS3Error(w, http.StatusForbidden, "SignatureDoesNotMatch", "The link is signed for GET.")
		return
	}

	content, err := locations.OpenLayerLocation(r.Context(), parseLayerLocation(r, a.parts))
	if err != nil {
		writeLayerLocationErr(w, err)
		return
	}

	w.Header().Set("Content-Type", "application/zip")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(content))
}

func writeLayerLocationErr(w http.ResponseWriter, err error) {
	msg := cerrors.Message(err)

	switch cerrors.ReasonOf(err) {
	case sdrv.ReasonLocationExpired:
		writeS3Error(w, http.StatusForbidden, "AccessDenied", msg)
	case sdrv.ReasonLocationSignature:
		writeS3Error(w, http.StatusForbidden, "SignatureDoesNotMatch", msg)
	default:
		if cerrors.IsNotFound(err) {
			writeS3Error(w, http.StatusNotFound, "NoSuchKey", msg)
			return
		}

		writeS3Error(w, http.StatusInternalServerError, "InternalError", msg)
	}
}

// s3Error is S3's error document. A layer link is an S3 URL to its caller.
type s3Error struct {
	XMLName xml.Name `xml:"Error"`
	Code    string   `xml:"Code"`
	Message string   `xml:"Message"`
}

func writeS3Error(w http.ResponseWriter, status int, code, msg string) {
	wire.WriteXML(w, status, s3Error{Code: code, Message: msg})
}
