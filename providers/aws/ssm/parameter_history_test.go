package ssm_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/services/parameterstore/driver"
)

// TestHistoryKeepsEachVersion: every version of a parameter keeps the
// description and the tier it was written with.
func TestHistoryKeepsEachVersion(t *testing.T) {
	m := newMock()

	for _, cfg := range []driver.PutConfig{
		{Name: "/p", Value: "1", Type: "String", Description: "first"},
		{Name: "/p", Value: "2", Type: "String", Overwrite: true},
		{Name: "/p", Value: "3", Type: "String", Overwrite: true, Description: "third", Tier: "Advanced"},
	} {
		if _, _, err := m.PutParameter(t.Context(), cfg); err != nil {
			t.Fatalf("PutParameter: %v", err)
		}
	}

	versions, err := m.GetParameterHistory(t.Context(), "/p", false)
	if err != nil {
		t.Fatalf("GetParameterHistory: %v", err)
	}

	want := [][2]string{{"first", "Standard"}, {"first", "Standard"}, {"third", "Advanced"}}
	if len(versions) != len(want) {
		t.Fatalf("%d versions, want %d", len(versions), len(want))
	}

	for i, w := range want {
		if got := [2]string{versions[i].Description, versions[i].Tier}; got != w {
			t.Errorf("version %d = %v, want %v", i+1, got, w)
		}
	}
}
