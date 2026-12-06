package aws

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

const s3TagReaderPolicy = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:ListTagsForResource",` +
	`"Resource":"arn:aws:s3:::data"}]}`

// TestAuthzMatrixS3Control authorizes S3 Control tagging per operation on the
// bucket ARN the request names. The ARN is percent-encoded in the path, as the
// SDK sends it.
func TestAuthzMatrixS3Control(t *testing.T) {
	ts, cloud := matrixServer(t, nil)
	seedS3(t, cloud)

	if err := cloud.S3.PutBucketTagging(context.Background(), "data", map[string]string{"env": "dev"}); err != nil {
		t.Fatalf("PutBucketTagging: %v", err)
	}

	reader := userWithPolicy(t, cloud, "tagreader", s3TagReaderPolicy)
	account := map[string]string{"X-Amz-Account-Id": "000000000000"}
	tags := func(method, bucket, query, body string) sreq {
		return sreq{method: method, path: "/v20180820/tags/" + strings.ReplaceAll(url.PathEscape("arn:aws:s3:::"+bucket), ":", "%3A") + query, body: body,
			service: "s3", header: account}
	}

	status, body := doSigned(t, ts, reader, tags(http.MethodGet, "data", "", ""))
	wantStatus(t, status, body, http.StatusOK)

	status, body = doSigned(t, ts, reader, tags(http.MethodGet, "other", "", ""))
	wantDenied(t, status, body, "s3:ListTagsForResource on resource: arn:aws:s3:::other")

	status, body = doSigned(t, ts, reader, tags(http.MethodPost, "data", "",
		`<TagResourceRequest><Tags><Tag><Key>env</Key><Value>prod</Value></Tag></Tags></TagResourceRequest>`))
	wantDenied(t, status, body, "s3:TagResource on resource: arn:aws:s3:::data")

	status, body = doSigned(t, ts, reader, tags(http.MethodDelete, "data", "?tagKeys=env", ""))
	wantDenied(t, status, body, "s3:UntagResource on resource: arn:aws:s3:::data")

	got, err := cloud.S3.GetBucketTagging(context.Background(), "data")
	if err != nil || got["env"] != "dev" || len(got) != 1 {
		t.Fatalf("tags after denied writes = %v, %v; want env=dev", got, err)
	}
}
