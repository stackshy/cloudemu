package s3

import (
	"context"
	"maps"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

var _ driver.ObjectVersionTagger = (*Mock)(nil)

// PutObjectTagging replaces the tags of the current object.
func (m *Mock) PutObjectTagging(ctx context.Context, bucket, key string, tags map[string]string) error {
	return m.PutObjectVersionTagging(ctx, bucket, key, "", tags)
}

// GetObjectTagging returns the tags of the current object.
func (m *Mock) GetObjectTagging(ctx context.Context, bucket, key string) (map[string]string, error) {
	return m.GetObjectVersionTagging(ctx, bucket, key, "")
}

// DeleteObjectTagging removes all tags of the current object.
func (m *Mock) DeleteObjectTagging(ctx context.Context, bucket, key string) error {
	return m.DeleteObjectVersionTagging(ctx, bucket, key, "")
}

// PutObjectVersionTagging implements driver.ObjectVersionTagger.
func (m *Mock) PutObjectVersionTagging(_ context.Context, bucket, key, versionID string, tags map[string]string) error {
	if err := validateObjectTags(tags); err != nil {
		return err
	}

	return m.setObjectTags(bucket, key, versionID, tags)
}

// DeleteObjectVersionTagging implements driver.ObjectVersionTagger.
func (m *Mock) DeleteObjectVersionTagging(_ context.Context, bucket, key, versionID string) error {
	return m.setObjectTags(bucket, key, versionID, nil)
}

// GetObjectVersionTagging implements driver.ObjectVersionTagger.
func (m *Mock) GetObjectVersionTagging(_ context.Context, bucket, key, versionID string) (map[string]string, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	var tags map[string]string

	if versionID == "" {
		obj, found := bkt.objects.Get(key)
		if !found {
			return nil, cerrors.Newf(cerrors.NotFound, "object %q not found in bucket %q", key, bucket)
		}

		tags = obj.Tags
	} else {
		v, err := taggedVersion(bkt.vers.Load(), key, versionID)
		if err != nil {
			return nil, err
		}

		tags = v.tags
	}

	out := make(map[string]string, len(tags))
	maps.Copy(out, tags)

	return out, nil
}

// setObjectTags replaces the tags of one version, or of the current object when
// versionID is empty. A version in the history and the current object that is a
// copy of it change together. It runs inside vers.Mutate like every other
// writer of the current object, so no update is lost, and readers holding the
// previous record never see it change.
func (m *Mock) setObjectTags(bucket, key, versionID string, tags map[string]string) error {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	return bkt.vers.Mutate(func(vs *versionState) error {
		obj, current := bkt.objects.Get(key)
		v := currentVersionLocked(*vs, key)

		if versionID != "" {
			var err error
			if v, err = taggedVersion(*vs, key, versionID); err != nil {
				return err
			}

			current = current && obj.VersionID == versionID
		} else if !current {
			return cerrors.Newf(cerrors.NotFound, "object %q not found in bucket %q", key, bucket)
		}

		if v != nil {
			v.tags = maps.Clone(tags)
		}

		if current {
			cp := *obj
			cp.Tags = maps.Clone(tags)
			bkt.objects.Set(key, &cp)
		}

		return nil
	})
}

// taggedVersion returns the version a tag call names. A delete marker has no
// tags.
func taggedVersion(vs versionState, key, versionID string) (*s3Version, error) {
	v := findVersion(vs, key, versionID)
	if v == nil {
		return nil, cerrors.Newf(cerrors.NotFound, "version %q of %q not found", versionID, key)
	}

	if v.deleteMarker {
		return nil, driver.ErrDeleteMarker.WithDetails(driver.DeleteMarkerDetail{LastModified: v.lastModified, VersionID: v.versionID})
	}

	return v, nil
}
