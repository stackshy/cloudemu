package containers

import "testing"

func TestInProject(t *testing.T) {
	for key, want := range map[string]bool{
		"projects/p1": true, "projects/p1/topics/a": true, "p1": true, "p1/global/net": true, "p1 dataset": true, "p1\x00(default)\x00c": true,
		"projects/p10/topics/a": false, "p10/a": false, "projects/other/topics/p1": false, "us-central1/p1": false, "": false,
	} {
		if got := InProject(key, "p1"); got != want {
			t.Errorf("InProject(%q) = %v, want %v", key, got, want)
		}
	}

	if InProject("projects//topics/a", "") {
		t.Error("a key without a project is in no project")
	}
}
