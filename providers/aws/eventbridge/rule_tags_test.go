package eventbridge

import (
	"maps"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

// TestRuleTags: PutRule tags a new rule, ignores tags on an update, and a rule
// made again after a delete starts without the old tags.
func TestRuleTags(t *testing.T) {
	m, _ := newTestMock()
	arn := m.ruleARN(defaultBusName, "r")

	put := func(tags, want map[string]string) {
		t.Helper()

		if _, err := m.PutRule(t.Context(), &driver.RuleConfig{Name: "r", EventPattern: `{"source":["app"]}`, Tags: tags}); err != nil {
			t.Fatalf("PutRule: %v", err)
		}

		if got, err := m.ListResourceTags(t.Context(), arn); err != nil || !maps.Equal(got, want) {
			t.Fatalf("tags = %v, %v; want %v", got, err, want)
		}
	}

	put(map[string]string{"env": "prod"}, map[string]string{"env": "prod"})
	put(map[string]string{"env": "dev"}, map[string]string{"env": "prod"})

	if err := m.DeleteRule(t.Context(), "", "r"); err != nil {
		t.Fatalf("DeleteRule: %v", err)
	}

	put(nil, nil)
}
