package gcpfilter

import "testing"

func TestAIPFilter(t *testing.T) {
	item := map[string]any{
		"name":       "projects/p/instances/i/backups/Howl",
		"state":      "READY",
		"createTime": "2018-03-28T14:00:00.5Z",
		"sizeBytes":  "20000000000",
		"metadata":   map[string]any{"@type": "type.googleapis.com/x.CreateBackupMetadata", "sourceBackup": "test"},
	}
	fields := []string{"name", "state", "create_time", "size_bytes", "metadata", "error"}

	for expr, want := range map[string]bool{
		"":           true,
		"name:howl":  true,
		"NAME:HOWL":  true,
		"name:other": false,
		`(name:howl) AND (create_time < "2018-03-28T14:50:00Z")`: true,
		`create_time > "2018-03-28T14:00:00Z"`:                   true,
		`create_time < "2018-03-28T14:00:00Z"`:                   false,
		"size_bytes > 10000000000":                               true,
		"size_bytes < 10000000000":                               false,
		"state:CREATING OR state:ready":                          true,
		"NOT state:READY":                                        false,
		"NOT (state:CREATING OR name:other)":                     true,
		"error:*":                                                false,
		"(metadata.@type=type.googleapis.com/x.CreateBackupMetadata) AND metadata.source_backup:test": true,
	} {
		f, err := CompileAIP(expr, fields...)
		if err != nil {
			t.Fatalf("%q: %v", expr, err)
		}

		if got := f.Match(item); got != want {
			t.Errorf("%q = %v, want %v", expr, got, want)
		}
	}

	for _, expr := range []string{"nope:1", "name:", "(name:a", "NOT", "name:a OR", "state:x OR nope:y"} {
		if _, err := CompileAIP(expr, fields...); err == nil {
			t.Errorf("%q: want an error", expr)
		}
	}

	// The Compute dialect keeps its case-sensitive matching.
	f, err := Compile("state = ready")
	if err != nil || f.Match(item) {
		t.Fatalf("Compile became case-insensitive: %v", err)
	}
}

func TestAIPLabelKeysKeepUnderscores(t *testing.T) {
	item := map[string]any{"settings": map[string]any{"userLabels": map[string]string{"costcenter": "a1"}}}

	for expr, want := range map[string]bool{
		"settings.userLabels.costcenter:a1":  true,
		"settings.user_labels.costcenter:a1": true,
		"settings.userLabels.cost_center:a1": false,
		"settings.userLabels.cost_center:*":  false,
	} {
		f, err := CompileAIP(expr)
		if err != nil {
			t.Fatalf("%s: %v", expr, err)
		}

		if got := f.Match(item); got != want {
			t.Errorf("%s = %v, want %v", expr, got, want)
		}
	}
}
