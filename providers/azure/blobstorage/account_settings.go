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
	if strings.EqualFold(kind, driver.AzureManagementPolicyKind) {
		if err := checkManagementPolicy(props); err != nil {
			return driver.AccountSetting{}, err
		}
	}

	if strings.HasPrefix(strings.ToLower(kind), "tableacl/") {
		if err := checkTableACL(props); err != nil {
			return driver.AccountSetting{}, err
		}
	}

	s := driver.AccountSetting{Properties: slices.Clone(props), LastModified: m.opts.Clock.Now().UTC()}
	m.acctSettings.Set(settingKey(account, kind), s)

	return cloneSetting(s), nil
}

// checkTableACL refuses a table ACL Azure refuses: more than five access
// policies, or an identifier longer than 64 characters.
func checkTableACL(props []byte) error {
	var ids []driver.SignedIdentifier
	if err := json.Unmarshal(props, &ids); err != nil {
		return cerrors.New(cerrors.InvalidArgument, "the table ACL is not valid")
	}

	if len(ids) > 5 {
		return cerrors.Newf(cerrors.InvalidArgument,
			"too many access policies: %d given, at most 5 allowed", len(ids))
	}

	for _, id := range ids {
		if len(id.ID) > 64 {
			return cerrors.Newf(cerrors.InvalidArgument,
				"the access policy identifier is too long: at most 64 characters")
		}
	}

	return nil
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

// policyRule is the part of a lifecycle rule that Azure's checks read.
type policyRule struct {
	Name       string `json:"name"`
	Definition struct {
		Filters struct {
			BlobTypes []string `json:"blobTypes"`
		} `json:"filters"`
		// Actions holds the actions for baseBlob, snapshot and version.
		Actions map[string]map[string]json.RawMessage `json:"actions"`
	} `json:"definition"`
}

// checkManagementPolicy refuses the properties of a management policy without a
// policy or with a rule that Azure does not accept.
func checkManagementPolicy(props []byte) error {
	if !hasPolicy(props) {
		return invalidPolicy("The management policy requires properties.policy.")
	}

	var p struct {
		Policy struct {
			Rules []policyRule `json:"rules"`
		} `json:"policy"`
	}

	if err := json.Unmarshal(props, &p); err != nil {
		return invalidPolicy("The rules of the management policy are not valid.")
	}

	names := make(map[string]bool, len(p.Policy.Rules))

	for i := range p.Policy.Rules {
		rule := &p.Policy.Rules[i]
		if names[rule.Name] {
			return invalidRule(rule.Name, "The rule name is not unique in the policy.")
		}

		names[rule.Name] = true

		if err := rule.check(); err != nil {
			return err
		}
	}

	return nil
}

// check refuses a blob type that has no lifecycle rules and a rule that does nothing.
func (r *policyRule) check() error {
	for _, t := range r.Definition.Filters.BlobTypes {
		if !strings.EqualFold(t, "blockBlob") && !strings.EqualFold(t, "appendBlob") {
			return invalidRule(r.Name, "Invalid value for parameter : blobType"+policyExamples)
		}
	}

	for _, actions := range r.Definition.Actions {
		for _, action := range actions {
			if v := string(action); v != "null" && v != "false" {
				return nil
			}
		}
	}

	return invalidRule(r.Name, "Invalid value for parameter : actions"+policyExamples)
}

// policyExamples ends the message for a value Azure does not accept in a rule.
const policyExamples = " For more information, see - https://aka.ms/managementpolicyexamples"

func invalidRule(name, why string) error {
	return cerrors.NewReason(cerrors.InvalidArgument, "InvalidManagementPolicyRule", "ManagementPolicy rule "+name+" is invalid. "+why)
}

func invalidPolicy(message string) error {
	return cerrors.NewReason(cerrors.InvalidArgument, "InvalidRequestContent", message)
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
