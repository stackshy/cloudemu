// Package gcsobject renders a Cloud Storage object as the storage#object JSON
// resource. The JSON API answers it, and an object event carries it.
package gcsobject

import (
	"net/url"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const (
	defaultStorageClass = "STANDARD"
	// EncryptionAES256 is the one algorithm of a customer-supplied key.
	EncryptionAES256 = "AES256"
)

// Resource is the storage#object resource without its ACL.
type Resource struct {
	Kind                    string            `json:"kind"`
	ID                      string            `json:"id"`
	Name                    string            `json:"name"`
	Bucket                  string            `json:"bucket"`
	Generation              string            `json:"generation"`
	Metageneration          string            `json:"metageneration"`
	ContentType             string            `json:"contentType,omitempty"`
	Size                    string            `json:"size"`
	MD5Hash                 string            `json:"md5Hash,omitempty"`
	CRC32C                  string            `json:"crc32c,omitempty"`
	ETag                    string            `json:"etag,omitempty"`
	StorageClass            string            `json:"storageClass,omitempty"`
	CacheControl            string            `json:"cacheControl,omitempty"`
	ContentEncoding         string            `json:"contentEncoding,omitempty"`
	ContentDisposition      string            `json:"contentDisposition,omitempty"`
	ContentLanguage         string            `json:"contentLanguage,omitempty"`
	TimeCreated             string            `json:"timeCreated,omitempty"`
	Updated                 string            `json:"updated,omitempty"`
	TimeDeleted             string            `json:"timeDeleted,omitempty"`
	Metadata                map[string]string `json:"metadata,omitempty"`
	TemporaryHold           bool              `json:"temporaryHold,omitempty"`
	EventBasedHold          bool              `json:"eventBasedHold,omitempty"`
	RetentionExpirationTime string            `json:"retentionExpirationTime,omitempty"`
	SelfLink                string            `json:"selfLink,omitempty"`
	MediaLink               string            `json:"mediaLink,omitempty"`

	ComponentCount     int                 `json:"componentCount,omitempty"`
	CustomerEncryption *CustomerEncryption `json:"customerEncryption,omitempty"`
	Retention          *Retention          `json:"retention,omitempty"`
	SoftDeleteTime     string              `json:"softDeleteTime,omitempty"`
	HardDeleteTime     string              `json:"hardDeleteTime,omitempty"`
}

// Retention is an object's own retention configuration.
type Retention struct {
	Mode            string `json:"mode,omitempty"`
	RetainUntilTime string `json:"retainUntilTime,omitempty"`
}

// CustomerEncryption names the customer-supplied key of an object.
type CustomerEncryption struct {
	EncryptionAlgorithm string `json:"encryptionAlgorithm"`
	KeySha256           string `json:"keySha256"`
}

// New renders info. baseURL (scheme://host) starts the object's links.
func New(info *driver.ObjectInfo, bucket, baseURL string) Resource {
	generation := strconv.FormatInt(max(info.Generation, 1), 10)
	path := "/storage/v1/b/" + bucket + "/o/" + strings.ReplaceAll(url.QueryEscape(info.Key), "+", "%20")

	res := Resource{
		Kind:               "storage#object",
		ID:                 bucket + "/" + info.Key + "/" + generation,
		Name:               info.Key,
		Bucket:             bucket,
		Generation:         generation,
		Metageneration:     strconv.FormatInt(max(info.Metageneration, 1), 10),
		ContentType:        info.ContentType,
		Size:               strconv.FormatInt(info.Size, 10),
		MD5Hash:            info.MD5,
		CRC32C:             info.CRC32C,
		ETag:               info.ETag,
		StorageClass:       or(info.StorageClass, defaultStorageClass),
		CacheControl:       info.CacheControl,
		ContentEncoding:    info.ContentEncoding,
		ContentDisposition: info.ContentDisposition,
		ContentLanguage:    info.ContentLanguage,
		// timeCreated is fixed at the first write and updated moves on. A
		// provider that keeps no creation time leaves Created empty.
		TimeCreated:             or(info.Created, info.LastModified),
		Updated:                 info.LastModified,
		TimeDeleted:             info.Deleted,
		Metadata:                info.Metadata,
		TemporaryHold:           info.TemporaryHold,
		EventBasedHold:          info.EventBasedHold,
		RetentionExpirationTime: info.RetentionExpiration,
		SelfLink:                baseURL + path,
		MediaLink:               baseURL + "/download" + path + "?generation=" + generation + "&alt=media",
		ComponentCount:          info.ComponentCount,
		SoftDeleteTime:          info.SoftDeleteTime,
		HardDeleteTime:          info.HardDeleteTime,
	}

	if info.RetentionMode != "" {
		res.Retention = &Retention{Mode: info.RetentionMode, RetainUntilTime: info.RetainUntilTime}
	}

	// The hashes of a customer-encrypted object are only shown to a request
	// that carries the key.
	if info.CustomerKeySHA256 != "" {
		res.CustomerEncryption = &CustomerEncryption{EncryptionAlgorithm: EncryptionAES256, KeySha256: info.CustomerKeySHA256}
		res.MD5Hash, res.CRC32C = "", ""
	}

	return res
}

func or(s, fallback string) string {
	if s == "" {
		return fallback
	}

	return s
}
