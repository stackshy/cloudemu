package sesv2

import (
	"context"
	"slices"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/sesv2/driver"
)

const (
	quotaWindow = 24 * time.Hour
	// simulatorDomain is the mailbox simulator, whose mail is not counted
	// against the sending quota.
	simulatorDomain = "@simulator.amazonses.com"

	maxWebsiteURL         = 1000
	maxUseCaseDescription = 5000
	maxAdditionalContacts = 4
	minContactAddress     = 6
	maxContactAddress     = 254
)

// GetAccount returns the account-level SES attributes.
func (m *Mock) GetAccount(_ context.Context) (*driver.Account, error) {
	m.acctMu.RLock()
	out := m.account
	out.SuppressedReasons = append([]string(nil), m.account.SuppressedReasons...)
	out.Details = copyDetails(m.account.Details)
	m.acctMu.RUnlock()

	m.dashMu.RLock()
	out.Vdm = m.vdm
	out.DedicatedIPAutoWarmup = m.autoWarmupEnabled
	m.dashMu.RUnlock()

	out.SentLast24Hours = float64(m.recipientsSince(m.now().Add(-quotaWindow)))

	return &out, nil
}

func copyDetails(in *driver.AccountDetails) *driver.AccountDetails {
	if in == nil {
		return nil
	}

	out := *in
	out.AdditionalContactEmailAddresses = slices.Clone(in.AdditionalContactEmailAddresses)

	return &out
}

// recipientsSince counts the recipients of the messages sent after t. SES
// quotas are based on recipients, not messages.
func (m *Mock) recipientsSince(t time.Time) int {
	m.sentMu.RLock()
	defer m.sentMu.RUnlock()

	n := 0

	for i := range m.sent {
		msg := &m.sent[i]
		if !msg.SentAt.After(t) {
			continue
		}

		for _, addrs := range [][]string{msg.ToAddresses, msg.CcAddresses, msg.BccAddresses} {
			for _, a := range addrs {
				if !strings.HasSuffix(strings.ToLower(strings.TrimSuffix(a, ">")), simulatorDomain) {
					n++
				}
			}
		}
	}

	return n
}

// PutAccountSendingAttributes toggles account-wide sending.
func (m *Mock) PutAccountSendingAttributes(_ context.Context, sendingEnabled bool) error {
	m.acctMu.Lock()
	defer m.acctMu.Unlock()

	m.account.SendingEnabled = sendingEnabled

	return nil
}

// PutAccountSuppressionAttributes sets the account-wide suppressed reasons.
func (m *Mock) PutAccountSuppressionAttributes(_ context.Context, suppressedReasons []string) error {
	m.acctMu.Lock()
	defer m.acctMu.Unlock()

	m.account.SuppressedReasons = append([]string(nil), suppressedReasons...)

	return nil
}

// PutAccountDetails stores the submitted account details and applies the
// requested production access at once, without a review.
//
//nolint:gocritic // in is a large value struct; kept by value to match the driver interface.
func (m *Mock) PutAccountDetails(_ context.Context, in driver.PutAccountDetailsInput) error {
	if err := validateAccountDetails(&in.AccountDetails); err != nil {
		return err
	}

	m.acctMu.Lock()
	defer m.acctMu.Unlock()

	d := copyDetails(&in.AccountDetails)

	if old := m.account.Details; old != nil {
		if d.ContactLanguage == "" {
			d.ContactLanguage = old.ContactLanguage
		}

		if d.UseCaseDescription == "" {
			d.UseCaseDescription = old.UseCaseDescription
		}

		if len(d.AdditionalContactEmailAddresses) == 0 {
			d.AdditionalContactEmailAddresses = old.AdditionalContactEmailAddresses
		}
	}

	m.account.Details = d

	if in.ProductionAccessEnabled != nil {
		m.account.ProductionAccessEnabled = *in.ProductionAccessEnabled
	}

	return nil
}

func validateAccountDetails(d *driver.AccountDetails) error {
	switch {
	case d.MailType != driver.MailTypeMarketing && d.MailType != driver.MailTypeTransactional:
		return cerrors.New(cerrors.InvalidArgument, "MailType must be MARKETING or TRANSACTIONAL")
	case d.WebsiteURL == "" || len(d.WebsiteURL) > maxWebsiteURL:
		return cerrors.Newf(cerrors.InvalidArgument, "WebsiteURL must have 1 to %d characters", maxWebsiteURL)
	case d.ContactLanguage != "" && d.ContactLanguage != driver.ContactLanguageEnglish &&
		d.ContactLanguage != driver.ContactLanguageJapanese:
		return cerrors.New(cerrors.InvalidArgument, "ContactLanguage must be EN or JA")
	case len(d.UseCaseDescription) > maxUseCaseDescription:
		return cerrors.Newf(cerrors.InvalidArgument, "UseCaseDescription must have at most %d characters", maxUseCaseDescription)
	}

	return validateContacts(d.AdditionalContactEmailAddresses)
}

func validateContacts(addrs []string) error {
	if len(addrs) > maxAdditionalContacts {
		return cerrors.Newf(cerrors.InvalidArgument, "AdditionalContactEmailAddresses must have at most %d items", maxAdditionalContacts)
	}

	if slices.ContainsFunc(addrs, invalidContact) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"AdditionalContactEmailAddresses must be email addresses of %d to %d characters", minContactAddress, maxContactAddress)
	}

	return nil
}

func invalidContact(addr string) bool {
	at := strings.LastIndex(addr, "@")

	return len(addr) < minContactAddress || len(addr) > maxContactAddress || at < 1 || at == len(addr)-1
}

// PutAccountVdmAttributes sets the account-wide VDM configuration.
func (m *Mock) PutAccountVdmAttributes(_ context.Context, attrs driver.VdmAttributes) error {
	if attrs.Status == "" || !validFeatureStatus(attrs.Status) {
		return cerrors.New(cerrors.InvalidArgument, "VdmEnabled must be ENABLED or DISABLED")
	}

	if !validFeatureStatus(attrs.EngagementMetrics) || !validFeatureStatus(attrs.OptimizedSharedDelivery) {
		return cerrors.New(cerrors.InvalidArgument, "EngagementMetrics and OptimizedSharedDelivery must be ENABLED or DISABLED")
	}

	if mode := attrs.GuardianActionMode; mode != "" && mode != driver.ActionModeManual && mode != driver.ActionModeAuto {
		return cerrors.New(cerrors.InvalidArgument, "ActionMode must be MANUAL or AUTO")
	}

	m.dashMu.Lock()
	defer m.dashMu.Unlock()

	m.vdm = attrs

	return nil
}

// validFeatureStatus accepts a feature status, or none.
func validFeatureStatus(s string) bool {
	return s == "" || s == driver.FeatureEnabled || s == driver.FeatureDisabled
}

// PutAccountPricingAttributes is accepted as a no-op; the emulator has no
// pricing tier to configure.
func (*Mock) PutAccountPricingAttributes(_ context.Context) error {
	return nil
}
