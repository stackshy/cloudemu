package virtualmachines

import "testing"

func TestRunCommandNameIgnoresCase(t *testing.T) {
	got, err := new(Mock).GetRunCommand(t.Context(), "eastus", "runshellscript")
	if err != nil || got.ID != "RunShellScript" {
		t.Errorf("got %+v, %v; want RunShellScript", got, err)
	}
}
