// Package s3control implements the resource tagging operations of the AWS S3
// Control REST+XML API as a server.Handler. Point the real aws-sdk-go-v2 S3
// Control client at a Server registered with this handler and bucket tags
// round-trip through the same storage driver the S3 handler uses, so tags set
// here are visible to GetBucketTagging and the reverse.
//
// The AWS Terraform provider (6.x) reads and writes aws_s3_bucket tags through
// these operations before falling back to the S3 bucket tagging API.
//
// Coverage (v20180820 REST, general purpose bucket ARNs):
//
//	GET    /v20180820/tags/{arn}                ListTagsForResource
//	POST   /v20180820/tags/{arn}                TagResource
//	DELETE /v20180820/tags/{arn}?tagKeys=...    UntagResource
package s3control

import (
	"encoding/xml"
	"net/http"
	"sort"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsauthz"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const (
	serviceName = "s3"
	tagsPrefix  = "/v20180820/tags/"
	xmlns       = "http://awss3control.amazonaws.com/doc/2018-08-20/"

	// accountHeader is sent on every S3 Control request. Requiring it keeps a
	// path-style S3 request for a bucket named "v20180820" on the S3 handler.
	accountHeader = "X-Amz-Account-Id"

	// arnParts is the number of colon-separated fields in an ARN.
	arnParts = 6

	opListTags = "ListTagsForResource"
	opTag      = "TagResource"
	opUntag    = "UntagResource"
)

// Handler serves S3 Control resource tagging against a bucket driver.
type Handler struct {
	bucket driver.Bucket
}

// New returns an S3 Control handler backed by b.
func New(b driver.Bucket) *Handler {
	return &Handler{bucket: b}
}

// Matches claims /v20180820/tags/ requests that carry the S3 Control account
// header. It must register before the permissive S3 REST fallback.
func (*Handler) Matches(r *http.Request) bool {
	return claimsRequest(r)
}

// Routes declares the S3 Control tagging API, which carries the account in a
// header.
func (*Handler) Routes() []server.Route {
	return []server.Route{
		{Service: serviceName, Match: server.Match{PathPrefix: tagsPrefix}, Owns: claimsRequest},
	}
}

// claimsRequest reports whether r is a request this handler serves.
func claimsRequest(r *http.Request) bool {
	return strings.HasPrefix(r.URL.Path, tagsPrefix) && r.Header.Get(accountHeader) != ""
}

// IAMService returns the IAM service prefix of the operations served here.
func (*Handler) IAMService() string { return serviceName }

// WriteAccessDenied writes the 403 this service returns when IAM denies a
// call, in its own XML error shape.
func (*Handler) WriteAccessDenied(w http.ResponseWriter, _ *http.Request, msg string) {
	writeError(w, http.StatusForbidden, "AccessDenied", msg)
}

// IAMChecks names the action and resource of a request. The S3 tagging
// actions on a bucket are s3:ListTagsForResource, s3:TagResource and
// s3:UntagResource, all on the bucket ARN.
func (*Handler) IAMChecks(r *http.Request, _ awsauthz.Scope) ([]awsauthz.Check, bool) {
	action, ok := operation(r.Method)
	if !ok {
		return nil, false
	}

	return awsauthz.Single(serviceName+":"+action, resourceARN(r)), true
}

// ServeHTTP dispatches on the method.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	op, ok := operation(r.Method)
	if !ok {
		writeError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "the specified method is not allowed against this resource")
		return
	}

	bucket, ok := bucketName(resourceARN(r))
	if !ok {
		writeError(w, http.StatusBadRequest, "InvalidRequest", "the resource ARN is not a supported S3 resource")
		return
	}

	switch op {
	case opListTags:
		h.listTags(w, r, bucket)
	case opTag:
		h.tagResource(w, r, bucket)
	default:
		h.untagResource(w, r, bucket)
	}
}

// operation maps a method to the S3 Control tagging operation it runs.
func operation(method string) (string, bool) {
	switch method {
	case http.MethodGet:
		return opListTags, true
	case http.MethodPost:
		return opTag, true
	case http.MethodDelete:
		return opUntag, true
	default:
		return "", false
	}
}

// resourceARN is the ARN path parameter, already percent-decoded.
func resourceARN(r *http.Request) string {
	return strings.TrimPrefix(r.URL.Path, tagsPrefix)
}

// bucketName extracts the bucket from a general purpose bucket ARN,
// arn:<partition>:s3:::<bucket>.
func bucketName(arn string) (string, bool) {
	parts := strings.SplitN(arn, ":", arnParts)
	if len(parts) != arnParts || parts[0] != "arn" || parts[1] == "" || parts[2] != serviceName ||
		parts[3] != "" || parts[4] != "" {
		return "", false
	}

	bucket := parts[5]
	if bucket == "" || strings.Contains(bucket, "/") {
		return "", false
	}

	return bucket, true
}

func (h *Handler) listTags(w http.ResponseWriter, r *http.Request, bucket string) {
	tags, err := h.bucket.GetBucketTagging(r.Context(), bucket)
	if err != nil {
		writeErr(w, err)
		return
	}

	// Unlike GetBucketTagging, an untagged bucket answers with an empty list.
	resp := listTagsResult{Xmlns: xmlns, Tags: []tagXML{}}

	keys := make([]string, 0, len(tags))
	for k := range tags {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	for _, k := range keys {
		resp.Tags = append(resp.Tags, tagXML{Key: k, Value: tags[k]})
	}

	wire.WriteXML(w, http.StatusOK, resp)
}

// tagResource adds the given tags, overwriting the values of existing keys.
func (h *Handler) tagResource(w http.ResponseWriter, r *http.Request, bucket string) {
	var body tagResourceRequest
	if err := xml.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "MalformedXML", "could not parse request body")
		return
	}

	tags, err := h.bucket.GetBucketTagging(r.Context(), bucket)
	if err != nil {
		writeErr(w, err)
		return
	}

	merged := make(map[string]string, len(tags)+len(body.Tags))
	for k, v := range tags {
		merged[k] = v
	}

	for _, t := range body.Tags {
		merged[t.Key] = t.Value
	}

	if err := h.bucket.PutBucketTagging(r.Context(), bucket, merged); err != nil {
		writeErr(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// untagResource removes the keys named by the tagKeys query parameters.
func (h *Handler) untagResource(w http.ResponseWriter, r *http.Request, bucket string) {
	tags, err := h.bucket.GetBucketTagging(r.Context(), bucket)
	if err != nil {
		writeErr(w, err)
		return
	}

	remaining := make(map[string]string, len(tags))
	for k, v := range tags {
		remaining[k] = v
	}

	for _, k := range r.URL.Query()["tagKeys"] {
		delete(remaining, k)
	}

	if len(remaining) == 0 {
		err = h.bucket.DeleteBucketTagging(r.Context(), bucket)
	} else {
		err = h.bucket.PutBucketTagging(r.Context(), bucket, remaining)
	}

	if err != nil {
		writeErr(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

type tagXML struct {
	Key   string `xml:"Key"`
	Value string `xml:"Value"`
}

type listTagsResult struct {
	XMLName xml.Name `xml:"ListTagsForResourceResult"`
	Xmlns   string   `xml:"xmlns,attr"`
	Tags    []tagXML `xml:"Tags>Tag"`
}

type tagResourceRequest struct {
	XMLName xml.Name `xml:"TagResourceRequest"`
	Tags    []tagXML `xml:"Tags>Tag"`
}

// errorResponse is the S3 Control error shape: unlike S3, the <Error> element
// is wrapped in <ErrorResponse>.
type errorResponse struct {
	XMLName xml.Name `xml:"ErrorResponse"`
	Error   struct {
		Code    string `xml:"Code"`
		Message string `xml:"Message"`
	} `xml:"Error"`
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	var resp errorResponse

	resp.Error.Code = code
	resp.Error.Message = msg

	wire.WriteXML(w, status, resp)
}

// writeErr maps a driver error to an S3 Control error response.
func writeErr(w http.ResponseWriter, err error) {
	msg := cerrors.Message(err)

	switch {
	case cerrors.IsNotFound(err):
		writeError(w, http.StatusNotFound, "NoSuchBucket", msg)
	case cerrors.IsInvalidArgument(err):
		writeError(w, http.StatusBadRequest, "InvalidRequest", msg)
	default:
		writeError(w, http.StatusInternalServerError, "InternalError", msg)
	}
}
