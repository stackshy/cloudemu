package gcp_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"strings"

	"google.golang.org/api/option"
	"google.golang.org/api/storage/v1"
)

// badStorage sends Cloud Storage requests that the API refuses. Each row makes
// the bucket they use; after the first it is there already.
func badStorage() []refusal {
	const (
		bucket  = "refused-storage"
		missing = "refused-none"
	)

	call := func(do func(*storage.Service) (any, error)) func(context.Context, option.ClientOption) error {
		refused := sdkCall(storage.NewService, do)

		return func(ctx context.Context, o option.ClientOption) error {
			_ = sdkCall(storage.NewService, func(s *storage.Service) (any, error) {
				return s.Buckets.Insert("demo", &storage.Bucket{Name: bucket}).Do()
			})(ctx, o)

			return refused(ctx, o)
		}
	}

	upload := func(algorithm, key, sum string) func(context.Context, option.ClientOption) error {
		return call(func(s *storage.Service) (any, error) {
			c := s.Objects.Insert(bucket, &storage.Object{Name: "o"}).Media(strings.NewReader("data"))
			c.Header().Set("X-Goog-Encryption-Algorithm", algorithm)
			c.Header().Set("X-Goog-Encryption-Key", key)
			c.Header().Set("X-Goog-Encryption-Key-Sha256", sum)

			return c.Do()
		})
	}

	key := []byte(strings.Repeat("k", 32))
	sum := sha256.Sum256(key)
	encoded, digest := base64.StdEncoding.EncodeToString(key), base64.StdEncoding.EncodeToString(sum[:])

	return []refusal{
		{"storage bucket without a name", call(func(s *storage.Service) (any, error) {
			return s.Buckets.Insert("demo", &storage.Bucket{}).Do()
		})},
		{"storage missing bucket", call(func(s *storage.Service) (any, error) { return s.Buckets.Get(missing).Do() })},
		{"storage layout of a missing bucket", call(func(s *storage.Service) (any, error) {
			return s.Buckets.GetStorageLayout(missing).Do()
		})},
		{"storage policy of a missing bucket", call(func(s *storage.Service) (any, error) { return s.Buckets.GetIamPolicy(missing).Do() })},
		{"storage permissions on a missing bucket", call(func(s *storage.Service) (any, error) {
			return s.Buckets.TestIamPermissions(missing, []string{"storage.buckets.get"}).Do()
		})},
		{"storage notifications of a missing bucket", call(func(s *storage.Service) (any, error) {
			return s.Notifications.List(missing).Do()
		})},
		{"storage folders of a missing bucket", call(func(s *storage.Service) (any, error) {
			return s.ManagedFolders.List(missing).Do()
		})},
		{"storage patch metageneration match", call(func(s *storage.Service) (any, error) {
			return s.Buckets.Patch(bucket, &storage.Bucket{}).IfMetagenerationMatch(99).Do()
		})},
		{"storage patch metageneration not match", call(func(s *storage.Service) (any, error) {
			return s.Buckets.Patch(bucket, &storage.Bucket{}).IfMetagenerationNotMatch(1).Do()
		})},
		{"storage patch of a missing bucket", call(func(s *storage.Service) (any, error) {
			return s.Buckets.Patch(missing, &storage.Bucket{}).IfMetagenerationMatch(1).Do()
		})},
		{"storage patch of a missing bucket with another metageneration", call(func(s *storage.Service) (any, error) {
			return s.Buckets.Patch(missing, &storage.Bucket{}).IfMetagenerationMatch(5).Do()
		})},
		{"storage delete metageneration match", call(func(s *storage.Service) (any, error) {
			return nil, s.Buckets.Delete(bucket).IfMetagenerationMatch(99).Do()
		})},
		{"storage key algorithm", upload("AES128", encoded, digest)},
		{"storage key format", upload("AES256", "c2hvcnQ=", digest)},
		{"storage key hash", upload("AES256", encoded, "bad")},
		{"storage HMAC key without an account", call(func(s *storage.Service) (any, error) {
			return s.Projects.HmacKeys.Create("demo", "").Do()
		})},
	}
}
