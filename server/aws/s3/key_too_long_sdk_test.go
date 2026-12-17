// key_too_long_sdk_test.go: real aws-sdk-go-v2 tests for the 1024-byte object
// key limit on PutObject (KeyTooLongError).
package s3_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
)

func TestSDKPutObjectKeyLength(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	mustCreateBucket(t, client, "keylen")

	put := func(key string) error {
		_, err := client.PutObject(ctx, &awss3.PutObjectInput{
			Bucket: aws.String("keylen"), Key: aws.String(key), Body: bytes.NewReader([]byte("hi")),
		})

		return err
	}

	tooLong := strings.Repeat("k", 1025)

	requireAPIError(t, put(tooLong), 400, "KeyTooLongError")
	requireNoObject(t, client, "keylen", tooLong)

	// The limit is in bytes, not characters: 513 two-byte characters is 1026 bytes.
	requireAPIError(t, put(strings.Repeat("é", 513)), 400, "KeyTooLongError")

	if err := put(strings.Repeat("k", 1024)); err != nil {
		t.Fatalf("PutObject with a 1024-byte key: %v", err)
	}
}
