package s3_test

import (
	"context"
	"encoding/xml"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"

	"github.com/stackshy/cloudemu/v2"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// TestSDKMissingBucketConfigReads: reading a configuration of a bucket that
// does not exist is NoSuchBucket, not the sub-resource's not-configured error
// or its default document.
func TestSDKMissingBucketConfigReads(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()
	b := aws.String("nobucket-zz")

	reads := map[string]func() error{
		"GetBucketPolicy": func() error {
			_, err := client.GetBucketPolicy(ctx, &awss3.GetBucketPolicyInput{Bucket: b})
			return err
		},
		"GetBucketCors": func() error {
			_, err := client.GetBucketCors(ctx, &awss3.GetBucketCorsInput{Bucket: b})
			return err
		},
		"GetBucketLifecycleConfiguration": func() error {
			_, err := client.GetBucketLifecycleConfiguration(ctx, &awss3.GetBucketLifecycleConfigurationInput{Bucket: b})
			return err
		},
		"GetBucketWebsite": func() error {
			_, err := client.GetBucketWebsite(ctx, &awss3.GetBucketWebsiteInput{Bucket: b})
			return err
		},
		"GetBucketEncryption": func() error {
			_, err := client.GetBucketEncryption(ctx, &awss3.GetBucketEncryptionInput{Bucket: b})
			return err
		},
		"GetBucketLogging": func() error {
			_, err := client.GetBucketLogging(ctx, &awss3.GetBucketLoggingInput{Bucket: b})
			return err
		},
		"GetBucketAcl": func() error {
			_, err := client.GetBucketAcl(ctx, &awss3.GetBucketAclInput{Bucket: b})
			return err
		},
	}

	for name, read := range reads {
		var apiErr smithy.APIError
		if err := read(); !errors.As(err, &apiErr) || apiErr.ErrorCode() != "NoSuchBucket" {
			t.Errorf("%s of a missing bucket = %v, want NoSuchBucket", name, err)
		}
	}
}

// TestMissingBucketSubresources reads every bucket sub-resource the handler
// serves, and writes the bucket ACL, on a bucket that does not exist.
func TestMissingBucketSubresources(t *testing.T) {
	srv := awsserver.New(awsserver.Drivers{S3: cloudemu.NewAWS().S3})

	check := func(method, sub string) {
		t.Helper()

		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(method, "/nobucket-zz?"+sub, http.NoBody))

		var body struct {
			Code string `xml:"Code"`
		}

		_ = xml.Unmarshal(rec.Body.Bytes(), &body)

		if rec.Code != http.StatusNotFound || body.Code != "NoSuchBucket" {
			t.Errorf("%s ?%s = %d %q, want 404 NoSuchBucket", method, sub, rec.Code, body.Code)
		}
	}

	for _, sub := range []string{
		"policy", "cors", "website", "lifecycle", "replication", "encryption", "object-lock", "publicAccessBlock",
		"ownershipControls", "requestPayment", "accelerate", "logging", "location", "policyStatus",
		"tagging", "notification", "versioning", "acl", "uploads", "versions", "list-type=2",
	} {
		check(http.MethodGet, sub)
	}

	check(http.MethodPut, "acl")
}
