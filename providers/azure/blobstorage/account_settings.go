package blobstorage

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

var _ driver.AccountServiceSettings = (*Mock)(nil)

// settingKey keys one account's settings document. Account names cannot hold
// "/", so the key is unambiguous and a "name/" prefix bounds one account. A
// request that names no account is for the default one.
func settingKey(account, kind string) string {
	return cmp.Or(account, driver.AzureDefaultStorageAccount) + "/" + strings.ToLower(kind)
}

// SetAccountSetting implements driver.AccountServiceSettings. The document
// replaces any earlier one wholesale, as an ARM PUT does.
func (m *Mock) SetAccountSetting(_ context.Context, account, kind string, props []byte) (driver.AccountSetting, error) {
	if strings.EqualFold(kind, driver.AzureManagementPolicyKind) && !hasPolicy(props) {
		return driver.AccountSetting{}, cerrors.NewReason(cerrors.InvalidArgument, "InvalidRequestContent",
			"The management policy requires properties.policy.")
	}

	s := driver.AccountSetting{Properties: slices.Clone(props), LastModified: m.opts.Clock.Now().UTC()}
	m.acctSettings.Set(settingKey(account, kind), s)

	return cloneSetting(s), nil
}

// AccountSetting implements driver.AccountServiceSettings.
func (m *Mock) AccountSetting(_ context.Context, account, kind string) (driver.AccountSetting, bool, error) {
	s, ok := m.acctSettings.Get(settingKey(account, kind))

	return cloneSetting(s), ok, nil
}

// DeleteAccountSetting implements driver.AccountServiceSettings.
func (m *Mock) DeleteAccountSetting(ctx context.Context, account, kind string) (bool, error) {
	if !strings.Contains(kind, "/") {
		defer m.Extensions().DeletedID(ctx, nil, containers.ChildID(m.accountID(ctx, account), kind, "default"))
	}

	return m.acctSettings.Delete(settingKey(account, kind)), nil
}

// hasPolicy reports whether the properties of a management policy hold one.
func hasPolicy(props []byte) bool {
	var p struct {
		Policy json.RawMessage `json:"policy"`
	}

	return json.Unmarshal(props, &p) == nil && len(p.Policy) > 0 && string(p.Policy) != "null"
}

// CheckManagementPolicy returns NotFound for an account without a management
// policy.
//
//cloudemu:nointercept AccountSetting is the operation; this judges a miss
func (m *Mock) CheckManagementPolicy(account string) error {
	if _, ok := m.acctSettings.Get(settingKey(account, driver.AzureManagementPolicyKind)); ok {
		return nil
	}

	return policyNotFound(account)
}

// CheckManagementPolicyName returns NotFound for any policy but "default", the
// only one an account has.
//
//cloudemu:nointercept a check of the policy's name; no Azure operation
func (*Mock) CheckManagementPolicyName(account, name string) error {
	if strings.EqualFold(name, "default") {
		return nil
	}

	return policyNotFound(account)
}

// CheckBlobServiceName returns InvalidArgument for any blob service but
// "default", the only one an account has.
//
//cloudemu:nointercept a check of the service's name; no Azure operation
func (*Mock) CheckBlobServiceName(name string) error {
	if strings.EqualFold(name, "default") {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument, "The blob service name %q is not valid. The only name is \"default\".", name)
}

func policyNotFound(account string) error {
	return cerrors.NewReason(cerrors.NotFound, "ManagementPolicyNotFound", "No ManagementPolicy found for account "+account)
}

// deleteAccountSettings drops every settings document of one account.
func (m *Mock) deleteAccountSettings(account string) {
	prefix := account + "/"

	for _, k := range m.acctSettings.Keys() {
		if strings.HasPrefix(k, prefix) {
			m.acctSettings.Delete(k)
		}
	}
}

func cloneSetting(s driver.AccountSetting) driver.AccountSetting {
	s.Properties = slices.Clone(s.Properties)

	return s
}
