package emr_test

import (
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/features/recorder"
)

// TestChainSeesEMR: the recorder and an injected error see one read and one
// write of EMR, and a refused write stores nothing.
func TestChainSeesEMR(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	rec, inj := recorder.New(clock), inject.NewInjector()
	m := cloudemu.NewAWS(config.WithClock(clock), config.WithInterceptors(rec, inj)).EMR
	injected := cerrors.New(cerrors.PermissionDenied, "injected")

	for _, op := range []string{"CreateSecurityConfiguration", "ListSecurityConfigurations"} {
		inj.Set(inject.Rule{Native: "emr", Operation: op}, injected, inject.NewCountdown(1))
	}

	if _, err := m.CreateSecurityConfiguration(t.Context(), "sc", "{}"); !cerrors.IsPermissionDenied(err) {
		t.Fatalf("CreateSecurityConfiguration = %v, want the injected error", err)
	}

	if _, err := m.ListSecurityConfigurations(t.Context()); !cerrors.IsPermissionDenied(err) {
		t.Fatalf("ListSecurityConfigurations = %v, want the injected error", err)
	}

	list, err := m.ListSecurityConfigurations(t.Context())
	if err != nil || len(list) != 0 {
		t.Fatalf("ListSecurityConfigurations = %+v, %v; want none, nil", list, err)
	}

	for op, want := range map[string]int{"CreateSecurityConfiguration": 1, "ListSecurityConfigurations": 2} {
		if got := rec.CallCountFor("emr", op); got != want {
			t.Errorf("recorded %s calls = %d, want %d", op, got, want)
		}
	}
}
