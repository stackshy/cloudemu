package iam

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// EnsureSystemManagedKey returns the account's Google-managed key, or stores
// the candidate as that key when it has none. The lookup and the insert share
// the lifecycle lock, so concurrent first signatures agree on one key. The
// caller makes the candidate outside the lock, since key generation is slow.
func (m *Mock) EnsureSystemManagedKey(_ context.Context, userName, accessKeyID, secretAccessKey string) (*driver.AccessKeyInfo, error) {
	if accessKeyID == "" || !strings.Contains(secretAccessKey, systemKeyMarker) {
		return nil, cerrors.New(cerrors.InvalidArgument, "a Google-managed key needs an id and system-managed key material")
	}

	m.life.Lock()
	defer m.life.Unlock()

	if !m.users.Has(userName) {
		return nil, cerrors.Newf(cerrors.NotFound, "service account %q not found", userName)
	}

	for _, ak := range m.accessKeys.SortedValues() {
		if ak.UserName == userName && strings.Contains(ak.SecretAccessKey, systemKeyMarker) {
			info := toAccessKeyInfo(ak)
			return &info, nil
		}
	}

	ak := &accessKeyData{
		AccessKeyID:     accessKeyID,
		SecretAccessKey: secretAccessKey,
		UserName:        userName,
		Status:          keyStatusActive,
		CreatedAt:       m.opts.Clock.Now().UTC().Format(timeFormat),
	}

	if !m.accessKeys.SetIfAbsent(accessKeyID, ak) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "access key %q already exists", accessKeyID)
	}

	info := toAccessKeyInfo(ak)

	return &info, nil
}
