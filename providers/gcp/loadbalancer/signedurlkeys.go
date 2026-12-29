package loadbalancer

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

var _ driver.GCPSignedURLKeys = (*Mock)(nil)

const (
	// maxSignedURLKeys is how many signed URL keys one backend may hold.
	maxSignedURLKeys = 3
	// signedURLKeyBytes is the decoded size of a key value.
	signedURLKeyBytes = 16

	fieldCDNPolicy = "cdnPolicy"
)

// AddGCPSignedURLKey implements driver.GCPSignedURLKeys.
//
//cloudemu:operation compute
func (m *Mock) AddGCPSignedURLKey(ctx context.Context, collection, scope, name string, key driver.GCPSignedURLKey) error {
	if err := checkSignedURLKey(&key); err != nil {
		return err
	}

	return m.changeKeyNames(ctx, collection, scope, name, func(names []string) ([]string, error) {
		if slices.Contains(names, key.KeyName) {
			return nil, cerrors.Newf(cerrors.AlreadyExists, "The signed URL key '%s' already exists", key.KeyName)
		}

		if len(names) >= maxSignedURLKeys {
			return nil, cerrors.Newf(cerrors.InvalidArgument,
				"Invalid value for field 'signedUrlKeyResource.keyName': '%s'. A backend can have at most %d signed URL keys.",
				key.KeyName, maxSignedURLKeys)
		}

		return append(slices.Clone(names), key.KeyName), nil
	})
}

// DeleteGCPSignedURLKey implements driver.GCPSignedURLKeys.
//
//cloudemu:operation compute
func (m *Mock) DeleteGCPSignedURLKey(ctx context.Context, collection, scope, name, keyName string) error {
	return m.changeKeyNames(ctx, collection, scope, name, func(names []string) ([]string, error) {
		i := slices.Index(names, keyName)
		if i < 0 {
			return nil, cerrors.Newf(cerrors.NotFound, "The signed URL key '%s' was not found", keyName)
		}

		return slices.Delete(slices.Clone(names), i, i+1), nil
	})
}

// checkSignedURLKey checks the name and that the value is an RFC 4648 section 5
// base64url 128-bit key.
func checkSignedURLKey(key *driver.GCPSignedURLKey) error {
	if !rfc1035.MatchString(key.KeyName) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value for field 'signedUrlKeyResource.keyName': '%s'. Must be a match of regex '(?:[a-z](?:[-a-z0-9]{0,61}[a-z0-9])?)'",
			key.KeyName)
	}

	raw, err := base64.URLEncoding.DecodeString(key.KeyValue)
	if err != nil {
		raw, err = base64.RawURLEncoding.DecodeString(key.KeyValue)
	}

	if err != nil || len(raw) != signedURLKeyBytes {
		return cerrors.New(cerrors.InvalidArgument,
			"Invalid value for field 'signedUrlKeyResource.keyValue'. The key value must be a 128-bit key encoded as RFC 4648 Section 5 base64url.")
	}

	return nil
}

func (m *Mock) changeKeyNames(ctx context.Context, collection, scope, name string, change func([]string) ([]string, error)) error {
	if collection == driver.GCPBackendBucketCollection {
		return m.UpdateGCPBackendBucket(ctx, name, func(res *driver.GCPResource) error {
			body := cloneBody(res.Body)

			policy, _ := body[fieldCDNPolicy].(map[string]any)
			if policy == nil {
				policy = map[string]any{}
			}

			names, err := change(stringList(policy[driver.GCPSignedKeyNamesField]))
			if err != nil {
				return err
			}

			delete(policy, driver.GCPSignedKeyNamesField)

			if len(names) > 0 {
				policy[driver.GCPSignedKeyNamesField] = anyList(names)
			}

			body[fieldCDNPolicy] = policy
			res.Body = body

			return nil
		})
	}

	var changeErr error

	err := m.PatchGCPBackendService(ctx, driver.GCPScopedName(scope, name), func(tg *driver.TargetGroupInfo) {
		var names []string

		decodeJSONTag(tg.Tags, driver.GCPServiceSignedKeysTag, &names)

		if names, changeErr = change(names); changeErr != nil {
			return
		}

		delete(tg.Tags, driver.GCPServiceSignedKeysTag)

		if raw, err := json.Marshal(names); err == nil && len(names) > 0 {
			tg.Tags[driver.GCPServiceSignedKeysTag] = string(raw)
		}

		driver.BumpGCPGeneration(tg.Tags, driver.GCPServiceGenerationTag)
	})
	if err != nil {
		return err
	}

	return changeErr
}

func decodeJSONTag(tags map[string]string, key string, out any) {
	if raw := tags[key]; raw != "" {
		_ = json.Unmarshal([]byte(raw), out)
	}
}

func anyList(in []string) []any {
	out := make([]any, len(in))
	for i := range in {
		out[i] = in[i]
	}

	return out
}
