package sesv2_test

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/aws/sesv2"
	"github.com/stackshy/cloudemu/v2/services/sesv2/driver"
)

func details(production bool) driver.PutAccountDetailsInput {
	return driver.PutAccountDetailsInput{
		AccountDetails: driver.AccountDetails{
			MailType: driver.MailTypeTransactional, WebsiteURL: "https://example.com",
			ContactLanguage: driver.ContactLanguageEnglish, UseCaseDescription: "receipts",
			AdditionalContactEmailAddresses: []string{"ops@example.com"},
		},
		ProductionAccessEnabled: &production,
	}
}

func account(t *testing.T, m *sesv2.Mock) *driver.Account {
	t.Helper()

	a, err := m.GetAccount(context.Background())
	if err != nil {
		t.Fatalf("GetAccount: %v", err)
	}

	return a
}

func TestAccountDetails(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)

	if d := account(t, m).Details; d != nil {
		t.Fatalf("details of a new account = %+v, want none", d)
	}

	in := details(true)
	if err := m.PutAccountDetails(ctx, in); err != nil {
		t.Fatalf("PutAccountDetails: %v", err)
	}

	a := account(t, m)
	if a.Details == nil || !reflect.DeepEqual(*a.Details, in.AccountDetails) || !a.ProductionAccessEnabled {
		t.Fatalf("account = %+v, details %+v", a, a.Details)
	}

	// Only the required fields: the rest keeps its value.
	if err := m.PutAccountDetails(ctx, driver.PutAccountDetailsInput{
		AccountDetails: driver.AccountDetails{MailType: driver.MailTypeMarketing, WebsiteURL: "example.org"},
	}); err != nil {
		t.Fatalf("PutAccountDetails: %v", err)
	}

	want := in.AccountDetails
	want.MailType, want.WebsiteURL = driver.MailTypeMarketing, "example.org"

	if a = account(t, m); !reflect.DeepEqual(*a.Details, want) || !a.ProductionAccessEnabled {
		t.Fatalf("after the second put: %+v, production %v", *a.Details, a.ProductionAccessEnabled)
	}
}

func contacts(addrs ...string) func(*driver.PutAccountDetailsInput) {
	return func(in *driver.PutAccountDetailsInput) { in.AdditionalContactEmailAddresses = addrs }
}

func TestAccountDetailsValidation(t *testing.T) {
	ctx := context.Background()

	for name, tc := range map[string]struct {
		change func(*driver.PutAccountDetailsInput)
		ok     bool
	}{
		"no mail type":           {func(in *driver.PutAccountDetailsInput) { in.MailType = "" }, false},
		"unknown mail type":      {func(in *driver.PutAccountDetailsInput) { in.MailType = "SPAM" }, false},
		"no website":             {func(in *driver.PutAccountDetailsInput) { in.WebsiteURL = "" }, false},
		"website of 1000":        {func(in *driver.PutAccountDetailsInput) { in.WebsiteURL = strings.Repeat("a", 1000) }, true},
		"website of 1001":        {func(in *driver.PutAccountDetailsInput) { in.WebsiteURL = strings.Repeat("a", 1001) }, false},
		"no language":            {func(in *driver.PutAccountDetailsInput) { in.ContactLanguage = "" }, true},
		"unknown language":       {func(in *driver.PutAccountDetailsInput) { in.ContactLanguage = "FR" }, false},
		"4 contacts":             {contacts("a@b.co", "a@b.co", "a@b.co", "a@b.co"), true},
		"5 contacts":             {contacts("a@b.co", "a@b.co", "a@b.co", "a@b.co", "a@b.co"), false},
		"contact of 5":           {contacts("a@b.c"), false},
		"contact of 254":         {contacts("a@" + strings.Repeat("b", 252)), true},
		"contact of 255":         {contacts("a@" + strings.Repeat("b", 253)), false},
		"contact without @":      {contacts("example.com"), false},
		"contact without domain": {contacts("someone@"), false},
		"description of 5000":    {func(in *driver.PutAccountDetailsInput) { in.UseCaseDescription = strings.Repeat("a", 5000) }, true},
		"description of 5001":    {func(in *driver.PutAccountDetailsInput) { in.UseCaseDescription = strings.Repeat("a", 5001) }, false},
		"no production decision": {func(in *driver.PutAccountDetailsInput) { in.ProductionAccessEnabled = nil }, true},
	} {
		m := newMock(t)
		in := details(true)
		tc.change(&in)

		err := m.PutAccountDetails(ctx, in)
		if tc.ok != (err == nil) || (err != nil && !errors.IsInvalidArgument(err)) {
			t.Errorf("%s: err = %v, want accepted %v", name, err, tc.ok)
		}

		if a := account(t, m); err != nil && (a.Details != nil || a.ProductionAccessEnabled) {
			t.Errorf("%s: a refused request changed the account: %+v", name, a)
		}
	}
}

func TestAccountVdmAndWarmup(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)

	if a := account(t, m); a.Vdm.Status != driver.FeatureDisabled || !a.DedicatedIPAutoWarmup {
		t.Fatalf("new account: vdm %+v, warm-up %v", a.Vdm, a.DedicatedIPAutoWarmup)
	}

	vdm := driver.VdmAttributes{
		Status: driver.FeatureEnabled, EngagementMetrics: driver.FeatureEnabled,
		OptimizedSharedDelivery: driver.FeatureDisabled, GuardianActionMode: driver.ActionModeAuto,
	}
	if err := m.PutAccountVdmAttributes(ctx, vdm); err != nil {
		t.Fatalf("PutAccountVdmAttributes: %v", err)
	}

	if err := m.PutAccountDedicatedIPWarmupAttributes(ctx, false); err != nil {
		t.Fatalf("PutAccountDedicatedIPWarmupAttributes: %v", err)
	}

	for _, bad := range []driver.VdmAttributes{
		{},
		{Status: "on"},
		{Status: driver.FeatureEnabled, EngagementMetrics: "on"},
		{Status: driver.FeatureEnabled, OptimizedSharedDelivery: "on"},
		{Status: driver.FeatureEnabled, GuardianActionMode: "on"},
	} {
		if err := m.PutAccountVdmAttributes(ctx, bad); !errors.IsInvalidArgument(err) {
			t.Errorf("%+v: err = %v, want InvalidArgument", bad, err)
		}
	}

	if a := account(t, m); a.Vdm != vdm || a.DedicatedIPAutoWarmup {
		t.Fatalf("vdm %+v, warm-up %v", a.Vdm, a.DedicatedIPAutoWarmup)
	}

	raw, err := m.Snapshot(ctx, true)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	restored := newMock(t)
	if err := restored.Restore(ctx, raw); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	if a := account(t, restored); a.Vdm != vdm || a.DedicatedIPAutoWarmup {
		t.Fatalf("restored: vdm %+v, warm-up %v", a.Vdm, a.DedicatedIPAutoWarmup)
	}
}

// Files written before VDM and warm-up were reported leave out what was off.
func TestRestoreOldAccountFlags(t *testing.T) {
	ctx := context.Background()

	for name, tc := range map[string]struct {
		vdm  any
		want string
	}{
		"never set":   {nil, driver.FeatureDisabled},
		"vdm enabled": {true, driver.FeatureEnabled},
	} {
		raw, err := newMock(t).Snapshot(ctx, true)
		if err != nil {
			t.Fatal(err)
		}

		var file map[string]any
		if err := json.Unmarshal(raw, &file); err != nil {
			t.Fatal(err)
		}

		delete(file, "vdm")
		delete(file, "autoWarmupEnabled")

		if tc.vdm != nil {
			file["vdmEnabled"] = tc.vdm
		}

		if raw, err = json.Marshal(file); err != nil {
			t.Fatal(err)
		}

		m := newMock(t)
		if err := m.Restore(ctx, raw); err != nil {
			t.Fatal(err)
		}

		if a := account(t, m); a.Vdm.Status != tc.want || !a.DedicatedIPAutoWarmup {
			t.Errorf("%s: vdm %+v, warm-up %v", name, a.Vdm, a.DedicatedIPAutoWarmup)
		}
	}
}

func TestSentLast24Hours(t *testing.T) {
	ctx := context.Background()
	clock := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	m := sesv2.New(config.NewOptions(config.WithClock(clock), config.WithRegion("us-east-1"), config.WithAccountID("000000000000")))

	if _, err := m.CreateEmailIdentity(ctx, driver.CreateIdentityInput{EmailIdentity: "a@example.com"}); err != nil {
		t.Fatal(err)
	}

	want := func(n float64) {
		t.Helper()

		if got := account(t, m).SentLast24Hours; got != n {
			t.Fatalf("SentLast24Hours = %v, want %v", got, n)
		}
	}

	want(0)

	// Three recipients count; the mailbox simulator does not.
	if _, err := m.SendEmail(ctx, driver.SendEmailInput{
		FromAddress: "a@example.com", ToAddresses: []string{"b@example.com", "success@simulator.amazonses.com"},
		CcAddresses: []string{"c@example.com", "Bounce <bounce@simulator.amazonses.com>"}, BccAddresses: []string{"d@example.com"},
	}); err != nil {
		t.Fatal(err)
	}

	want(3)
	clock.Advance(time.Hour)

	res, err := m.SendBulkEmail(ctx, driver.SendBulkEmailInput{
		FromAddress: "a@example.com",
		Entries:     []driver.BulkEmailEntry{{}, {BccAddresses: []string{"b@example.com"}}, {CcAddresses: []string{"c@example.com"}}},
	})
	if err != nil {
		t.Fatal(err)
	}

	if len(res) != 3 || res[0].Status != driver.BulkStatusInvalidParameter || res[0].Error == "" || res[0].MessageID != "" {
		t.Fatalf("entry without a recipient: %+v", res)
	}

	for _, r := range res[1:] {
		if r.Status != driver.BulkStatusSuccess || r.MessageID == "" || r.Error != "" {
			t.Errorf("entry with one recipient: %+v", r)
		}
	}

	if n := len(m.ListSentMessages(ctx)); n != 3 {
		t.Errorf("%d messages recorded, want 3", n)
	}

	want(5)
	clock.Advance(23*time.Hour - time.Second)
	want(5)
	clock.Advance(time.Second)
	want(2)
	clock.Advance(time.Hour)
	want(0)
}
