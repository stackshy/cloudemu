package s3

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

const (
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
	if region == "" && err == nil {
		return false
	}

	if region != "" && op == opGetBucketConfig && a.sub == subLocation {
		writeLocation(w, region)
		return true
	}

	w.Header().Set("X-Amz-Bucket-Region", region)

	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusMovedPermanently)
		return true
	}

	writeErr(w, err)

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
	if r.Method != http.MethodPut || !claimsRequest(r) {
		return ""
	}

	if op, _ := classify(r); op != opCreateBucket {
		return ""
	}

	body, err := server.PeekBody(r, maxCreateBucketBody)
	if err != nil {
		return ""
	}

	region := decodeCreateBucketConfiguration(body).LocationConstraint
	if region == legacyEU {
		return euWest1
	}

	return region
}
