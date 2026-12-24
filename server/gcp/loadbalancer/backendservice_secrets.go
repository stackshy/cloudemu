package loadbalancer

// Write-only backend service secrets: iap.oauth2ClientSecret and
// securitySettings.awsV4Authentication.accessKey are stored but never
// returned. IAP reports the secret's SHA-256 instead.

import (
	"crypto/sha256"
	"encoding/hex"
)

const (
	fieldIAP          = "iap"
	fieldClientSecret = "oauth2ClientSecret"       //nolint:gosec // a JSON member name, not a credential
	fieldSecretSha256 = "oauth2ClientSecretSha256" //nolint:gosec // a JSON member name, not a credential
	fieldSecurity     = "securitySettings"
	fieldAWSAuth      = "awsV4Authentication"
	fieldAccessKey    = "accessKey"
)

// secretHolder is one object of a backend service that holds a secret.
type secretHolder struct {
	path  []string
	field string
}

func secretHolders() []secretHolder {
	return []secretHolder{
		{[]string{fieldIAP}, fieldClientSecret},
		{[]string{fieldSecurity, fieldAWSAuth}, fieldAccessKey},
	}
}

// objectAt returns the nested object at path, or nil when there is none.
func objectAt(m map[string]any, path []string) map[string]any {
	for _, k := range path {
		m, _ = m[k].(map[string]any)
	}

	return m
}

// redactSecrets removes the secrets from a response body.
func redactSecrets(out map[string]any) {
	if iap := objectAt(out, []string{fieldIAP}); iap != nil {
		delete(iap, fieldSecretSha256)

		if secret, _ := iap[fieldClientSecret].(string); secret != "" {
			sum := sha256.Sum256([]byte(secret))
			iap[fieldSecretSha256] = hex.EncodeToString(sum[:])
		}
	}

	for _, h := range secretHolders() {
		delete(objectAt(out, h.path), h.field)
	}
}

// dropUnsentSecrets treats an empty secret as not sent, and ignores the
// output-only hash.
func dropUnsentSecrets(patch map[string]any) {
	delete(objectAt(patch, []string{fieldIAP}), fieldSecretSha256)

	for _, h := range secretHolders() {
		if obj := objectAt(patch, h.path); obj != nil && isEmptyValue(obj[h.field]) {
			delete(obj, h.field)
		}
	}
}

// keepStoredSecrets carries a stored secret over a full replace that sends its
// object without it, since a client cannot read the secret back.
func keepStoredSecrets(next, prev map[string]string) {
	was, now := map[string]any{}, map[string]any{}
	decodeJSONTag(prev, bsExtraTag, &was)
	decodeJSONTag(next, bsExtraTag, &now)

	changed := false

	for _, h := range secretHolders() {
		from, to := objectAt(was, h.path), objectAt(now, h.path)
		if to == nil || from[h.field] == nil || to[h.field] != nil {
			continue
		}

		to[h.field] = from[h.field]
		changed = true
	}

	if changed {
		encodeJSONTag(next, bsExtraTag, now)
	}
}
