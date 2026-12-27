package memorystore

import cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"

// tlsCertificateJSON mirrors redis/v1 TlsCertificate.
type tlsCertificateJSON struct {
	SerialNumber    string `json:"serialNumber,omitempty"`
	Cert            string `json:"cert,omitempty"`
	CreateTime      string `json:"createTime,omitempty"`
	ExpireTime      string `json:"expireTime,omitempty"`
	SHA1Fingerprint string `json:"sha1Fingerprint,omitempty"`
}

func toServerCACerts(in []cachedriver.RedisServerCA) []tlsCertificateJSON {
	out := make([]tlsCertificateJSON, 0, len(in))
	for _, ca := range in {
		out = append(out, tlsCertificateJSON(ca))
	}

	return out
}
