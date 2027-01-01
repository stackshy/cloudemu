package gcprest

import (
	"slices"
	"testing"
)

func TestMaskedField(t *testing.T) {
	for _, tc := range []struct {
		name, mask, field string
		sub               []string
		ok                bool
	}{
		{"no mask overwrites all", "", "labels", nil, true},
		{"blank mask", " , ", "labels", nil, true},
		{"star", "*", "labels", nil, true},
		{"named", "description, labels", "labels", nil, true},
		{"proto form", "automated_backup_policy", "automatedBackupPolicy", nil, true},
		{"other field", "description", "labels", nil, false},
		{"longer name", "labelsExtra", "labels", nil, false},
		{"below", "policy.backup_window,policy.weeklySchedule.startTimes", "policy", []string{"backupWindow", "weeklySchedule"}, true},
		{"below and named", "policy.backupWindow,policy", "policy", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sub, ok := MaskedField(tc.mask, tc.field)
			if ok != tc.ok || !slices.Equal(sub, tc.sub) {
				t.Errorf("MaskedField(%q, %q) = %v, %v; want %v, %v", tc.mask, tc.field, sub, ok, tc.sub, tc.ok)
			}
		})
	}
}
