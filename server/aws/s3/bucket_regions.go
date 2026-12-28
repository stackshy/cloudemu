package s3

import (
	"bytes"
	"encoding/xml"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
)

const (
	codePermanentRedirect = "PermanentRedirect"
	// legacyEU is the LocationConstraint eu-west-1 had first.
	legacyEU = "EU"
	euWest1  = "eu-west-1"
)

// inOtherRegion answers a request for a bucket another region serves. S3 names
// that region in a 301, which the SDKs follow, and only GetBucketLocation
// works from everywhere. It returns false when there is nothing to answer.
func (h *Handler) inOtherRegion(w http.ResponseWriter, r *http.Request, op opID, a *opArgs) bool {
	if h.account == nil || a.bucket == "" || op == opCreateBucket {
		return false
	}

	region, err := h.account.BucketInOtherRegion(r.Context(), a.bucket)
	if err != nil {
		writeErr(w, err)
		return true
	}

	if region == "" {
		return false
	}

	if op == opGetBucketConfig && a.sub == subLocation {
		writeLocation(w, region)
		return true
	}

	w.Header().Set("X-Amz-Bucket-Region", region)

	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusMovedPermanently)
		return true
	}

	writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, codePermanentRedirect,
		"The bucket you are attempting to access must be addressed using the specified endpoint. "+
			"Please send all future requests to this endpoint."))

	return true
}

// writeLocation answers GetBucketLocation. us-east-1 is the empty constraint.
func writeLocation(w http.ResponseWriter, region string) {
	if region == usEast1 {
		region = ""
	}

	wire.WriteXML(w, http.StatusOK, locationXML{Xmlns: xmlns, Location: region})
}

// BucketRegion returns the region a CreateBucket names in its
// LocationConstraint, or "" for any other request. It leaves the body readable.
func BucketRegion(r *http.Request) string {
	if r.Method != http.MethodPut || r.URL.RawQuery != "" && r.URL.RawQuery != "x-id=CreateBucket" || r.ContentLength == 0 {
		return ""
	}

	if svc := awsquery.CredentialScopeService(r.Header.Get("Authorization")); svc != "" && svc != serviceName {
		return ""
	}

	if bucket, key := bucketAndKey(r); bucket == "" || key != "" {
		return ""
	}

	body, err := server.PeekBody(r, maxCreateBucketBody)
	if err != nil || !bytes.Contains(body, []byte("LocationConstraint")) {
		return ""
	}

	var cfg createBucketConfiguration
	if xml.Unmarshal(body, &cfg) != nil {
		return ""
	}

	if cfg.LocationConstraint == legacyEU {
		return euWest1
	}

	return cfg.LocationConstraint
}
