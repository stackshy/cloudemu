package s3

import (
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/sigv4"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const (
	// maxPostFields caps the fields of a form before the file, as S3 does.
	maxPostFields = 20 << 10
	// maxPostBody is the largest form: the file and room for the fields.
	maxPostBody = maxPutObjectSize + 1<<20
)

// postUpload is what a browser upload asks for beyond its PutObject.
type postUpload struct {
	form driver.PostForm
	// redirect and status are the success_action fields.
	redirect, status string
}

type postUploadKey struct{}

func postUploadOf(ctx context.Context) *postUpload {
	up, _ := ctx.Value(postUploadKey{}).(*postUpload)

	return up
}

// NormalizePostObject is the normalizer of the S3 browser upload (POST
// Object): a multipart form sent to a bucket. The upload becomes the PutObject
// it stands for, so routing, IAM and the handler treat it as one. The form
// needs a policy, which tells it from a form another service takes. Only the
// form fields count: a header of the request is not signed.
// https://docs.aws.amazon.com/AmazonS3/latest/API/RESTObjectPOST.html
func NormalizePostObject(r *http.Request) *http.Request {
	bucket, key := bucketAndKey(r)
	if r.Method != http.MethodPost || bucket == "" || key != "" || r.URL.RawQuery != "" {
		return r
	}

	media, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "multipart/form-data" {
		return r
	}

	body, err := server.PeekBody(r, maxPostBody)
	if err != nil {
		return r
	}

	if fields, file, ok := readPostForm(body, params["boundary"]); ok {
		fields["bucket"] = bucket

		return asPutObject(r, fields, file)
	}

	return r
}

// readPostForm returns the fields of a form by lower case name, and its file.
// What comes after the file is ignored. ok is false without a policy, a key or a
// file.
func readPostForm(body []byte, boundary string) (fields map[string]string, file []byte, ok bool) {
	fields = map[string]string{}
	parts := multipart.NewReader(bytes.NewReader(body), boundary)

	for left := int64(maxPostFields); ; {
		part, err := parts.NextRawPart()
		if err != nil {
			return nil, nil, false
		}

		name := strings.ToLower(part.FormName())
		if name == "file" {
			file, err = io.ReadAll(part)
			fields["key"] = strings.ReplaceAll(fields["key"], "${filename}", part.FileName())

			return fields, file, err == nil && fields["policy"] != "" && fields["key"] != ""
		}

		value, err := io.ReadAll(io.LimitReader(part, left+1))
		if left -= int64(len(value)); err != nil || left < 0 {
			return nil, nil, false
		}

		// The first of two fields with one name counts, for the policy too.
		if _, twice := fields[name]; !twice {
			fields[name] = string(value)
		}
	}
}

// asPutObject returns the PutObject r stands for.
func asPutObject(r *http.Request, fields map[string]string, file []byte) *http.Request {
	policy := fields["policy"]
	delete(fields, "policy") // the document is not a field it is about

	ctx := context.WithValue(r.Context(), postUploadKey{}, &postUpload{
		form:     driver.PostForm{Policy: policy, Fields: fields, Size: int64(len(file))},
		redirect: fields["success_action_redirect"], status: fields["success_action_status"],
	})

	if signed := postPolicy(fields, policy); signed != nil {
		ctx = sigv4.WithPostPolicy(ctx, signed)
	}

	out := r.Clone(ctx)
	out.Method = http.MethodPut
	out.Body, out.ContentLength = io.NopCloser(bytes.NewReader(file)), int64(len(file))

	out.URL.Path = "/" + fields["key"]
	if vhostBucket(r.Host) == "" {
		out.URL.Path = "/" + fields["bucket"] + out.URL.Path
	}

	out.URL.RawPath = ""
	out.RequestURI = out.URL.RequestURI()
	out.Header = http.Header{}

	for _, name := range []string{"Origin", "Referer", "User-Agent"} {
		if v := r.Header.Get(name); v != "" {
			out.Header.Set(name, v)
		}
	}

	for name, value := range fields {
		if postHeader(name) {
			out.Header.Set(name, value)
		}
	}

	if acl := fields["acl"]; acl != "" {
		out.Header.Set("X-Amz-Acl", acl)
	}

	if tags, ok := postTags(fields["tagging"]); ok {
		out.Header.Set("X-Amz-Tagging", tags)
	}

	return out
}

// postPolicy returns the signed policy of a form, in either signature version, or
// nil for a form that names no signer.
func postPolicy(fields map[string]string, policy string) *sigv4.PostPolicy {
	switch {
	case fields["x-amz-signature"] != "" || fields["x-amz-credential"] != "":
		return &sigv4.PostPolicy{
			Policy: policy, Credential: fields["x-amz-credential"],
			Date: fields["x-amz-date"], Signature: fields["x-amz-signature"],
		}
	case fields["awsaccesskeyid"] != "":
		return &sigv4.PostPolicy{Policy: policy, AccessKeyID: fields["awsaccesskeyid"], Signature: fields["signature"]}
	}

	return nil
}

// postHeader reports whether a form field is a header of PutObject. A field
// that would make the request another operation, such as a copy, is not.
func postHeader(name string) bool {
	switch name {
	case "cache-control", "content-type", "content-disposition", "content-encoding", "content-md5", "expires",
		"x-amz-storage-class", "x-amz-website-redirect-location", "x-amz-security-token":
		return true
	}

	for _, prefix := range []string{"x-amz-meta-", "x-amz-server-side-encryption", "x-amz-checksum-", "x-amz-object-lock-"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}

	return false
}

// postTags turns the tagging field, a Tagging document, into the value of the
// x-amz-tagging header. A document that does not parse is passed on, so the
// upload is refused for it.
func postTags(doc string) (string, bool) {
	if doc == "" {
		return "", false
	}

	var t tagging
	if err := xml.NewDecoder(strings.NewReader(doc)).Decode(&t); err != nil { //nolint:gosec // capped, no external entities
		return doc, true
	}

	set := url.Values{}
	for _, tag := range t.TagSet {
		set.Add(tag.Key, tag.Value)
	}

	return set.Encode(), true
}

// postResponse is the body of an upload that asked for a 201.
type postResponse struct {
	XMLName  xml.Name `xml:"PostResponse"`
	Location string   `xml:"Location"`
	Bucket   string   `xml:"Bucket"`
	Key      string   `xml:"Key"`
	ETag     string   `xml:"ETag"`
}

// respond answers a stored upload the way the form asked: a redirect, a 200, a
// 201 with a body, else a 204.
func (up *postUpload) respond(w http.ResponseWriter, r *http.Request, bucket, key string) {
	etag := w.Header().Get("ETag")
	location := (&url.URL{Scheme: "http", Host: r.Host, Path: r.URL.Path}).String()

	if r.TLS != nil {
		location = "https" + strings.TrimPrefix(location, "http")
	}

	if to, err := url.Parse(up.redirect); up.redirect != "" && err == nil {
		q := to.Query()
		q.Set("bucket", bucket)
		q.Set("key", key)
		q.Set("etag", etag)
		to.RawQuery = q.Encode()

		w.Header().Set("Location", to.String())
		w.WriteHeader(http.StatusSeeOther)

		return
	}

	w.Header().Set("Location", location)

	switch up.status {
	case "200":
		w.WriteHeader(http.StatusOK)
	case "201":
		wire.WriteXML(w, http.StatusCreated, postResponse{Location: location, Bucket: bucket, Key: key, ETag: etag})
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
