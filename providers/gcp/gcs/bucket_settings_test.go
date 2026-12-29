package gcs

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

func TestBucketDefaultsAndLookup(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	err := m.CreateBucket(ctx, "")
	assert.True(t, cerrors.IsInvalidArgument(err), "%v", err)
	assert.Equal(t, "bucket name required", cerrors.Message(err))

	require.NoError(t, m.CreateBucket(ctx, "plain"))

	attrs, err := m.BucketAttrsGCS(ctx, "plain")
	require.NoError(t, err)
	assert.Equal(t, "US", attrs.Location)
	assert.Equal(t, "STANDARD", attrs.StorageClass)
	assert.Equal(t, int64(1), attrs.Metageneration)

	// A bucket restored from an old snapshot can have no metageneration.
	require.NoError(t, m.editSettings("plain", func(s *bucketSettings) error { s.metageneration = 0; return nil }))

	attrs, err = m.BucketAttrsGCS(ctx, "plain")
	require.NoError(t, err)
	assert.Equal(t, int64(1), attrs.Metageneration)

	b, err := m.GetBucketGCS(ctx, "plain")
	require.NoError(t, err)
	assert.Equal(t, "plain", b.Name)

	_, err = m.GetBucketGCS(ctx, "none")
	assert.True(t, cerrors.IsNotFound(err), "%v", err)

	info, err := m.PutObjectGCS(ctx, "plain", "o", nil, "", nil, nil, driver.GCSPrecondition{})
	require.NoError(t, err)
	assert.Equal(t, "application/octet-stream", info.ContentType)
}

func TestCheckBucketConditionGCS(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	one, two := int64(1), int64(2)

	require.NoError(t, m.CreateBucket(ctx, "cond"))
	require.NoError(t, m.CheckBucketConditionGCS(ctx, "cond", driver.GCSPrecondition{IfMetagenerationMatch: &one, IfMetagenerationNotMatch: &two}))

	for _, pre := range []driver.GCSPrecondition{{IfMetagenerationMatch: &two}, {IfMetagenerationNotMatch: &one}} {
		err := m.CheckBucketConditionGCS(ctx, "cond", pre)
		assert.Equal(t, driver.GCSReasonConditionNotMet, cerrors.ReasonOf(err), "%v", err)
	}
}

func TestCustomerKeyHashGCS(t *testing.T) {
	m := newTestMock()
	raw := []byte(strings.Repeat("k", customerKeyBytes))
	sum := sha256.Sum256(raw)
	key, digest := base64.StdEncoding.EncodeToString(raw), base64.StdEncoding.EncodeToString(sum[:])

	got, err := m.CustomerKeyHashGCS(driver.GCSCustomerKey{Algorithm: "AES256", Key: key, SHA256: digest})
	require.NoError(t, err)
	assert.Equal(t, digest, got)

	got, err = m.CustomerKeyHashGCS(driver.GCSCustomerKey{})
	require.NoError(t, err)
	assert.Empty(t, got)

	for reason, bad := range map[string]driver.GCSCustomerKey{
		driver.GCSReasonKeyAlgorithmInvalid: {Key: key, SHA256: digest},
		driver.GCSReasonKeyFormatInvalid:    {Algorithm: "AES256", Key: "c2hvcnQ=", SHA256: digest},
		driver.GCSReasonKeySHA256Invalid:    {Algorithm: "AES256", Key: key, SHA256: "bad"},
	} {
		_, err = m.CustomerKeyHashGCS(bad)
		assert.Equal(t, reason, cerrors.ReasonOf(err), "%v", err)
	}
}
