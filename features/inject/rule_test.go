package inject

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/stackshy/cloudemu/v2/config"
)

// TestInjectRuleLabels: a rule fails a call only when every label it names is
// the call's, and never a method that cannot return an error.
func TestInjectRuleLabels(t *testing.T) {
	putObject := config.Call{
		Op: config.Op{Service: "storage", Native: "s3", Operation: "PutObject", CanFail: true}, Cloud: "aws",
	}

	tests := []struct {
		name string
		rule Rule
		want bool
	}{
		{"every label", Rule{Cloud: "aws", Service: "storage", Native: "s3", Operation: "PutObject"}, true},
		{"cloud only", Rule{Cloud: "aws"}, true},
		{"service only", Rule{Service: "storage"}, true},
		{"native only", Rule{Native: "s3"}, true},
		{"other cloud", Rule{Cloud: "gcp", Service: "storage"}, false},
		{"other service", Rule{Service: "database"}, false},
		{"other native", Rule{Service: "storage", Native: "gcs"}, false},
		{"other operation", Rule{Native: "s3", Operation: "GetObject"}, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			inj, boom := NewInjector(), errors.New("boom")
			inj.Set(tc.rule, boom, Always{})

			for _, canFail := range []bool{true, false} {
				c := putObject
				c.CanFail = canFail
				reached := false

				err := inj.Intercept(t.Context(), &c, func(context.Context) error {
					reached = true

					return nil
				})

				injected := tc.want && canFail
				assert.Equal(t, injected, err != nil, "error")
				assert.Equal(t, !injected, reached, "provider reached")
			}
		})
	}
}

// TestInjectRulesAndRemoveMatching: Rules lists what is set in the order it
// is asked, and RemoveMatching compares only the fields its filter names.
func TestInjectRulesAndRemoveMatching(t *testing.T) {
	put := Rule{Cloud: "aws", Native: "s3", Operation: "PutObject"}
	get := Rule{Cloud: "aws", Native: "s3", Operation: "GetObject"}
	gcs := Rule{Cloud: "gcp", Native: "gcs", Operation: "PutObject"}

	inj, boom := NewInjector(), errors.New("boom")
	for _, r := range []Rule{put, get, gcs} {
		inj.Set(r, boom, NewCountdown(2))
	}

	rules := func() []Rule {
		var out []Rule
		for _, e := range inj.Rules() {
			out = append(out, e.Rule)
		}

		return out
	}

	assert.Equal(t, []Rule{put, get, gcs}, rules())
	assert.Equal(t, 0, inj.RemoveMatching(Rule{Cloud: "azure"}))
	assert.Equal(t, 1, inj.RemoveMatching(Rule{Native: "s3", Operation: "PutObject"}))
	assert.Equal(t, []Rule{get, gcs}, rules())
	assert.Equal(t, 2, inj.RemoveMatching(Rule{}), "an empty filter removes them all")
	assert.Empty(t, rules())
}

func TestInjectCountdownRemaining(t *testing.T) {
	p := NewCountdown(1)
	assert.Equal(t, 1, p.Remaining())
	p.ShouldInject()
	p.ShouldInject()
	assert.Equal(t, 0, p.Remaining())
}
