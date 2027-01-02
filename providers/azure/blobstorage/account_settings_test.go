package blobstorage

import (
	"context"
	"strings"
	"testing"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

func TestAccountSettingsSetGetDelete(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	if _, ok, _ := m.AccountSetting(ctx, "st1", "fileServices"); ok {
		t.Fatal("setting present before set")
	}

	set, err := m.SetAccountSetting(ctx, "st1", "fileServices", []byte(`{"cors":{}}`))
	if err != nil {
		t.Fatal(err)
	}

	if !set.LastModified.Equal(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("LastModified = %v, want the fake clock", set.LastModified)
	}

	// Kind matches case-insensitively, and the returned bytes are a copy.
	got, ok, _ := m.AccountSetting(ctx, "st1", "FILESERVICES")
	if !ok || string(got.Properties) != `{"cors":{}}` {
		t.Fatalf("AccountSetting = %q, %v", got.Properties, ok)
	}

	got.Properties[0] = 'X'

	if again, _, _ := m.AccountSetting(ctx, "st1", "fileServices"); string(again.Properties) != `{"cors":{}}` {
		t.Errorf("stored setting mutated through a read: %q", again.Properties)
	}

	if existed, _ := m.DeleteAccountSetting(ctx, "st1", "fileServices"); !existed {
		t.Error("delete reported absent")
	}

	if existed, _ := m.DeleteAccountSetting(ctx, "st1", "fileServices"); existed {
		t.Error("second delete reported present")
	}
}

func TestManagementPolicyRules(t *testing.T) {
	ctx := context.Background()

	const del = `{"baseBlob":{"delete":{"daysAfterModificationGreaterThan":30}}}`

	rule := func(name, blobTypes, actions string) string {
		return `{"name":"` + name + `","type":"Lifecycle","definition":{"filters":{"blobTypes":` + blobTypes +
			`},"actions":` + actions + `}}`
	}

	for name, tc := range map[string]struct {
		rules   string
		message string
	}{
		"one rule":                {rules: rule("a", `["blockBlob"]`, del)},
		"names differ in case":    {rules: rule("a", `["blockBlob"]`, del) + "," + rule("A", `["blockBlob"]`, del)},
		"both blob types":         {rules: rule("a", `["blockBlob","appendBlob"]`, del)},
		"blob type in lower case": {rules: rule("a", `["blockblob"]`, del)},
		"snapshot action only":    {rules: rule("a", `["blockBlob"]`, `{"snapshot":{"delete":{"daysAfterCreationGreaterThan":1}}}`)},
		"version action only":     {rules: rule("a", `["blockBlob"]`, `{"version":{"delete":{"daysAfterCreationGreaterThan":1}}}`)},
		"same name twice": {
			rules:   rule("a", `["blockBlob"]`, del) + "," + rule("a", `["appendBlob"]`, del),
			message: "ManagementPolicy rule a is invalid. The rule name is not unique in the policy.",
		},
		"unknown blob type": {
			rules:   rule("a", `["blockBlob","fooBlob"]`, del),
			message: "ManagementPolicy rule a is invalid. Invalid value for parameter : blobType ",
		},
		"no actions":    {rules: rule("a", `["blockBlob"]`, `{}`), message: "ManagementPolicy rule a is invalid. Invalid value for parameter : actions "},
		"null actions":  {rules: rule("a", `["blockBlob"]`, `null`), message: "ManagementPolicy rule a is invalid. Invalid value for parameter : actions "},
		"empty actions": {rules: rule("a", `["blockBlob"]`, `{"baseBlob":{}}`), message: "ManagementPolicy rule a is invalid. Invalid value for parameter : actions "},
		"no enabled action": {
			rules:   rule("a", `["blockBlob"]`, `{"baseBlob":{"delete":null,"enableAutoTierToHotFromCool":false}}`),
			message: "ManagementPolicy rule a is invalid. Invalid value for parameter : actions ",
		},
		"no definition":     {rules: `{"name":"a"}`, message: "ManagementPolicy rule a is invalid. Invalid value for parameter : actions "},
		"second rule wrong": {rules: rule("a", `["blockBlob"]`, del) + "," + rule("b", `["blockBlob"]`, `{}`), message: "ManagementPolicy rule b is invalid. Invalid value for parameter : actions "},
	} {
		t.Run(name, func(t *testing.T) {
			m := newTestMock()

			old := `{"policy":{"rules":[]}}`
			if _, err := m.SetAccountSetting(ctx, "st1", driver.AzureManagementPolicyKind, []byte(old)); err != nil {
				t.Fatal(err)
			}

			want := `{"policy":{"rules":[` + tc.rules + `]}}`

			_, err := m.SetAccountSetting(ctx, "st1", driver.AzureManagementPolicyKind, []byte(want))
			if tc.message == "" && err != nil {
				t.Fatalf("policy refused: %v", err)
			}

			if tc.message != "" {
				want = old

				if !cerrors.IsInvalidArgument(err) || cerrors.ReasonOf(err) != "InvalidManagementPolicyRule" ||
					!strings.Contains(err.Error(), tc.message) {
					t.Fatalf("err = %v, want InvalidManagementPolicyRule with %q", err, tc.message)
				}
			}

			if got, _, _ := m.AccountSetting(ctx, "st1", driver.AzureManagementPolicyKind); string(got.Properties) != want {
				t.Errorf("stored policy = %s, want %s", got.Properties, want)
			}
		})
	}
}

// TestDeleteStorageAccountPurgesOnlyItsSettings checks the cascade is bounded:
// deleting st1 keeps st10's settings.
func TestDeleteStorageAccountPurgesOnlyItsSettings(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	for _, name := range []string{"st1", "st10"} {
		mustCreateAccount(t, m, name, "sub", "rg")

		if _, err := m.SetAccountSetting(ctx, name, "managementPolicies", []byte(`{"policy":{}}`)); err != nil {
			t.Fatal(err)
		}
	}

	if err := m.DeleteStorageAccount(ctx, "st1"); err != nil {
		t.Fatal(err)
	}

	if _, ok, _ := m.AccountSetting(ctx, "st1", "managementPolicies"); ok {
		t.Error("st1 settings survived its delete")
	}

	if _, ok, _ := m.AccountSetting(ctx, "st10", "managementPolicies"); !ok {
		t.Error("deleting st1 removed st10's settings")
	}
}

func TestAccountSettingsSnapshotRoundTrip(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	if _, err := m.SetAccountSetting(ctx, "st1", "queueServices", []byte(`{"cors":{"corsRules":[]}}`)); err != nil {
		t.Fatal(err)
	}

	raw, err := snapshottest.Take(ctx, m, snapshot.Options{IncludeBodies: true})
	if err != nil {
		t.Fatal(err)
	}

	restored := newTestMock()
	if err := restored.Restore(ctx, raw); err != nil {
		t.Fatal(err)
	}

	got, ok, _ := restored.AccountSetting(ctx, "st1", "queueServices")
	if !ok || string(got.Properties) != `{"cors":{"corsRules":[]}}` || got.LastModified.IsZero() {
		t.Errorf("restored setting = %+v, %v", got, ok)
	}
}

// A table ACL with more than five access policies, or an identifier longer
// than 64 characters, is refused where it is stored.
func TestTableACLValidation(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	kind := driver.AzureTableACLKind("nums")

	many := `[{"ID":"a"},{"ID":"b"},{"ID":"c"},{"ID":"d"},{"ID":"e"},{"ID":"f"},{"ID":"g"}]`
	if _, err := m.SetAccountSetting(ctx, "acct1", kind, []byte(many)); !cerrors.IsInvalidArgument(err) {
		t.Errorf("seven policies: err = %v, want InvalidArgument", err)
	}

	long := `[{"ID":"` + strings.Repeat("x", 100) + `"}]`
	if _, err := m.SetAccountSetting(ctx, "acct1", kind, []byte(long)); !cerrors.IsInvalidArgument(err) {
		t.Errorf("long id: err = %v, want InvalidArgument", err)
	}

	if _, err := m.SetAccountSetting(ctx, "acct1", kind, []byte(`[{"ID":"read1"}]`)); err != nil {
		t.Errorf("valid ACL: %v", err)
	}
}
