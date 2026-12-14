package driver

import "testing"

func TestAzureStorageNameRules(t *testing.T) {
	cases := []struct {
		kind string
		name string
		want bool
	}{
		{"container", "$root", true},
		{"container", "$web", true},
		{"container", "$logs", true},
		{"container", "c1", false},
		{"container", "abc", true},
		{"container", "a--b", false},
		{"queue", "a-b", true},
		{"queue", "ab", false},
		{"queue", "a--b", false},
		{"queue", "-ab", false},
		{"queue", "ab-", false},
		{"table", "abc", true},
		{"table", "1ab", false},
		{"table", "a-b", false},
		{"table", "ab", false},
	}

	for _, c := range cases {
		var got bool

		switch c.kind {
		case "container":
			got = ValidAzureContainerName(c.name)
		case "queue":
			got = ValidAzureQueueName(c.name)
		default:
			got = ValidAzureTableName(c.name)
		}

		if got != c.want {
			t.Errorf("%s %q: got %v want %v", c.kind, c.name, got, c.want)
		}
	}
}
