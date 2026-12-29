package gcs

import (
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/gcsobject"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// uploadAttrs maps insert-time object metadata to driver attributes.
func uploadAttrs(meta *uploadMetadata) *storagedriver.GCSObjectAttrs {
	attrs := &storagedriver.GCSObjectAttrs{
		CacheControl:       meta.CacheControl,
		ContentEncoding:    meta.ContentEncoding,
		ContentDisposition: meta.ContentDisposition,
		ContentLanguage:    meta.ContentLanguage,
		StorageClass:       meta.StorageClass,
		ExpectedMD5:        meta.MD5Hash,
		ExpectedCRC32C:     meta.CRC32C,
		TemporaryHold:      meta.TemporaryHold,
		EventBasedHold:     meta.EventBasedHold,
	}

	if r := meta.Retention; r != nil {
		attrs.Retention = &storagedriver.GCSObjectRetention{Mode: r.Mode, RetainUntilTime: r.RetainUntilTime}
	}

	return attrs
}

// withRetentionPatch decodes the retention field of an object patch: null or an
// empty object removes the configuration.
func withRetentionPatch(upd *storagedriver.GCSObjectUpdate, raw json.RawMessage, override bool) error {
	upd.OverrideUnlockedRetention = override

	if len(raw) == 0 {
		return nil
	}

	var cfg *gcsobject.Retention
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return fmt.Errorf("invalid retention: %w", err)
	}

	if cfg == nil || (cfg.Mode == "" && cfg.RetainUntilTime == "") {
		upd.RemoveRetention = true
		return nil
	}

	upd.Retention = &storagedriver.GCSObjectRetention{Mode: cfg.Mode, RetainUntilTime: cfg.RetainUntilTime}

	return nil
}
