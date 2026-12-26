package driver

import "testing"

func TestWorkspaceSettingsDefaults(t *testing.T) {
	var s WorkspaceSettings

	f := s.EffectiveFeatures()
	if f["enableLogAccessUsingOnlyResourcePermissions"] != true || s.DailyQuota() != noDailyQuota {
		t.Fatalf("defaults = %v %v", f, s.DailyQuota())
	}

	quota := 2.5
	s = WorkspaceSettings{Features: map[string]any{"enableLogAccessUsingOnlyResourcePermissions": false}, DailyQuotaGb: &quota}

	if s.EffectiveFeatures()["enableLogAccessUsingOnlyResourcePermissions"] != false || s.DailyQuota() != quota {
		t.Fatalf("overrides = %v %v", s.EffectiveFeatures(), s.DailyQuota())
	}

	if Access("") != accessEnabled || Access("Disabled") != "Disabled" {
		t.Fatal("Access default")
	}
}
