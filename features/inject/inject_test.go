package inject

import (
	"context"
	"fmt"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAlways_ShouldInject(t *testing.T) {
	p := Always{}

	for i := 0; i < 10; i++ {
		assert.True(t, p.ShouldInject())
	}
}

func TestNthCall_ShouldInject(t *testing.T) {
	tests := []struct {
		name    string
		n       int
		calls   int
		expects []bool
	}{
		{
			name:    "every 2nd call",
			n:       2,
			calls:   6,
			expects: []bool{false, true, false, true, false, true},
		},
		{
			name:    "every 3rd call",
			n:       3,
			calls:   6,
			expects: []bool{false, false, true, false, false, true},
		},
		{
			name:    "every 1st call (always)",
			n:       1,
			calls:   3,
			expects: []bool{true, true, true},
		},
		{
			name:    "0 counts as 1",
			n:       0,
			calls:   3,
			expects: []bool{true, true, true},
		},
		{
			name:    "below 0 counts as 1",
			n:       -2,
			calls:   3,
			expects: []bool{true, true, true},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := NewNthCall(tc.n)

			for i, expected := range tc.expects {
				assert.Equal(t, expected, p.ShouldInject(), "call %d", i)
			}
		})
	}

	t.Run("zero value", func(t *testing.T) {
		assert.True(t, (&NthCall{}).ShouldInject())
	})
}

func TestProbabilistic_ShouldInject(t *testing.T) {
	tests := []struct {
		name string
		prob float64
	}{
		{name: "always inject", prob: 1.0},
		{name: "never inject", prob: 0.0},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := NewProbabilistic(tc.prob)

			for i := 0; i < 100; i++ {
				result := p.ShouldInject()

				switch tc.prob {
				case 1.0:
					assert.True(t, result)
				case 0.0:
					assert.False(t, result)
				}
			}
		})
	}
}

func TestCountdown_ShouldInject(t *testing.T) {
	tests := []struct {
		name    string
		n       int
		calls   int
		expects []bool
	}{
		{
			name:    "countdown 3",
			n:       3,
			calls:   5,
			expects: []bool{true, true, true, false, false},
		},
		{
			name:    "countdown 0",
			n:       0,
			calls:   2,
			expects: []bool{false, false},
		},
		{
			name:    "countdown 1",
			n:       1,
			calls:   3,
			expects: []bool{true, false, false},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := NewCountdown(tc.n)

			for i, expected := range tc.expects {
				assert.Equal(t, expected, p.ShouldInject(), "call %d", i)
			}
		})
	}
}

func call(service, operation string) *config.Call {
	return &config.Call{Op: config.Op{Service: service, Operation: operation, CanFail: true}}
}

func TestInjector_Set_And_Check(t *testing.T) {
	inj := NewInjector()
	testErr := fmt.Errorf("injected error")

	inj.Set(Rule{Service: "s3", Operation: "PutObject"}, testErr, Always{})

	err := inj.Check(call("s3", "PutObject"))
	require.Error(t, err)
	assert.Equal(t, testErr, err)
}

func TestInjector_Check_NoRule(t *testing.T) {
	inj := NewInjector()

	err := inj.Check(call("s3", "PutObject"))
	assert.NoError(t, err)
}

func TestInjector_Check_PolicySaysNo(t *testing.T) {
	inj := NewInjector()
	inj.Set(Rule{Service: "s3", Operation: "PutObject"}, fmt.Errorf("fail"), NewCountdown(0))

	err := inj.Check(call("s3", "PutObject"))
	assert.NoError(t, err)
}

func TestInjector_Remove(t *testing.T) {
	inj := NewInjector()
	inj.Set(Rule{Service: "s3", Operation: "PutObject"}, fmt.Errorf("fail"), Always{})

	inj.Remove(Rule{Service: "s3", Operation: "PutObject"})

	err := inj.Check(call("s3", "PutObject"))
	assert.NoError(t, err)
}

func TestInjector_Reset(t *testing.T) {
	inj := NewInjector()
	inj.Set(Rule{Service: "s3", Operation: "PutObject"}, fmt.Errorf("fail"), Always{})
	inj.Set(Rule{Service: "ec2", Operation: "RunInstances"}, fmt.Errorf("fail"), Always{})

	inj.Reset()

	assert.NoError(t, inj.Check(call("s3", "PutObject")))
	assert.NoError(t, inj.Check(call("ec2", "RunInstances")))
}

func TestInjector_MultipleRules(t *testing.T) {
	inj := NewInjector()
	err1 := fmt.Errorf("s3 error")
	err2 := fmt.Errorf("ec2 error")

	inj.Set(Rule{Service: "s3", Operation: "PutObject"}, err1, Always{})
	inj.Set(Rule{Service: "ec2", Operation: "RunInstances"}, err2, Always{})

	assert.Equal(t, err1, inj.Check(call("s3", "PutObject")))
	assert.Equal(t, err2, inj.Check(call("ec2", "RunInstances")))
	assert.NoError(t, inj.Check(call("lambda", "Invoke")))
}

// TestInjector_SetReplaces: setting a rule again changes its error and starts
// its policy over instead of adding a second one.
func TestInjector_SetReplaces(t *testing.T) {
	inj := NewInjector()
	rule := Rule{Service: "storage", Operation: "PutObject"}
	second := fmt.Errorf("second")

	inj.Set(rule, fmt.Errorf("first"), Always{})
	inj.Set(rule, second, NewCountdown(1))

	assert.Equal(t, second, inj.Check(call("storage", "PutObject")))
	assert.NoError(t, inj.Check(call("storage", "PutObject")))
}

// TestInjector_FirstFiringRuleWins: with two rules on one call, the first set
// whose policy fires decides the error.
func TestInjector_FirstFiringRuleWins(t *testing.T) {
	inj := NewInjector()
	once, always := fmt.Errorf("once"), fmt.Errorf("always")

	inj.Set(Rule{Service: "storage", Operation: "PutObject"}, once, NewCountdown(1))
	inj.Set(Rule{Service: "storage"}, always, Always{})

	assert.Equal(t, once, inj.Check(call("storage", "PutObject")))
	assert.Equal(t, always, inj.Check(call("storage", "PutObject")))
	assert.Equal(t, always, inj.Check(call("storage", "GetObject")))
}

// TestInjector_Intercept: the injected error replaces the provider call.
func TestInjector_Intercept(t *testing.T) {
	inj := NewInjector()
	boom := fmt.Errorf("boom")
	inj.Set(Rule{Service: "storage", Operation: "PutObject"}, boom, NewCountdown(1))

	reached := 0
	next := func(context.Context) error {
		reached++

		return nil
	}

	assert.Equal(t, boom, inj.Intercept(t.Context(), call("storage", "PutObject"), next))
	assert.Equal(t, 0, reached)

	require.NoError(t, inj.Intercept(t.Context(), call("storage", "PutObject"), next))
	assert.Equal(t, 1, reached)
}
