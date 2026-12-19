package gcs_test

import (
	"errors"
	"strings"
	"testing"

	"google.golang.org/api/googleapi"
)

func TestBucketNameValidation(t *testing.T) {
	for _, name := range []string{"A_B", "ab", "-abc", "abc_", "a b", strings.Repeat("a", 64), "goog-bucket", "my-google-bucket", "my-g00gle-bucket", "192.168.5.4", strings.Repeat("a", 64) + ".com", strings.Repeat("a.", 111) + "a"} {
		t.Run(name, func(t *testing.T) {
			ctx, client := newStorageClient(t)
			err := client.Bucket(name).Create(ctx, e2eProject, nil)
			var apiErr *googleapi.Error
			if !errors.As(err, &apiErr) || apiErr.Code != 400 {
				t.Fatalf("expected 400, got %v", err)
			}
			// Real GCS names the bucket in the message: Invalid bucket name: 'A_B'.
			if len(apiErr.Errors) == 0 || apiErr.Errors[0].Reason != "invalid" || apiErr.Message != "Invalid bucket name: '"+name+"'" {
				t.Fatalf("unexpected error: %+v", apiErr)
			}
		})
	}
	for _, name := range []string{"abc", "a_b", strings.Repeat("a", 62), strings.Repeat("a", 63), strings.Repeat("a", 63) + ".com", strings.Repeat("a.", 110) + "a", strings.Repeat("a.", 110) + "ab"} {
		t.Run(name, func(t *testing.T) {
			ctx, client := newStorageClient(t)
			if err := client.Bucket(name).Create(ctx, e2eProject, nil); err != nil {
				t.Fatal(err)
			}
		})
	}
}
