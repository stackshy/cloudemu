package gcs

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// maxComposeSources is the most source objects one compose accepts.
const maxComposeSources = 32

// ComposeObjectGCS concatenates the source objects' bytes (in order) into
// dstKey, minting a new generation for the destination and honoring the
// destination pre and each source's pinned generation.
func (m *Mock) ComposeObjectGCS(
	ctx context.Context, bucket, dstKey string, srcs []driver.GCSComposeSource,
	contentType string, metadata map[string]string, pre driver.GCSPrecondition,
) (*driver.ObjectInfo, error) {
	return m.ComposeWithAttrsGCS(ctx, bucket, dstKey, srcs, contentType, metadata, nil, pre)
}

// ComposeWithAttrsGCS is ComposeObjectGCS that also sets the destination's
// system properties.
func (m *Mock) ComposeWithAttrsGCS(
	ctx context.Context, bucket, dstKey string, srcs []driver.GCSComposeSource,
	contentType string, metadata map[string]string, attrs *driver.GCSObjectAttrs, pre driver.GCSPrecondition,
) (*driver.ObjectInfo, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	if err := validateComposeSourceCount(len(srcs)); err != nil {
		return nil, err
	}

	if err := validateNewObject(dstKey, attrs); err != nil {
		return nil, err
	}

	var (
		composed   []byte
		components int
		keySHA     string
	)

	if attrs != nil {
		keySHA = attrs.CustomerKeySHA256
	}

	for _, s := range srcs {
		srcObj, err := composeSource(bkt, s)
		if err != nil {
			return nil, err
		}

		if keyErr := m.VerifyCustomerKeyGCS(srcObj.CustomerKeySHA256, keySHA); keyErr != nil {
			return nil, keyErr
		}

		data, err := m.objectBytes(ctx, srcObj)
		if err != nil {
			return nil, err
		}

		composed = append(composed, data...)
		components += max(srcObj.ComponentCount, 1)

		if contentType == "" {
			contentType = srcObj.ContentType
		}
	}

	return m.storeObject(ctx, bucket, dstKey, composed, contentType, metadata, attrs, pre, components)
}

// validateComposeSourceCount checks the number of source objects of a compose.
func validateComposeSourceCount(count int) error {
	if count == 0 {
		return cerrors.New(cerrors.InvalidArgument, "You must provide at least one source component.")
	}

	if count > maxComposeSources {
		return cerrors.Newf(cerrors.InvalidArgument,
			"The number of source components provided (%d) exceeds the maximum (%d)", count, maxComposeSources)
	}

	return nil
}

func composeSource(bkt *bucketMeta, s driver.GCSComposeSource) (*gcsObject, error) {
	if s.Generation != nil && s.IfGenerationMatch != nil && *s.Generation != *s.IfGenerationMatch {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"Source object %q specifies a generation and an ifGenerationMatch that differ.", s.Key)
	}

	obj, ok := findGeneration(bkt, s.Key, s.Generation)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "source object %q not found in bucket %q", s.Key, bkt.Name)
	}

	if s.IfGenerationMatch != nil && obj.Generation != *s.IfGenerationMatch {
		return nil, cerrors.NewReason(cerrors.FailedPrecondition, driver.GCSReasonConditionNotMet,
			"conditionNotMet: source ifGenerationMatch")
	}

	return obj, nil
}
