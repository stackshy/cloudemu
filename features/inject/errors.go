package inject

import (
	"context"
	"slices"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
)

// Injector fails the driver calls its rules select. It is a
// config.Interceptor: pass it to a provider with config.WithInterceptors. One
// injector can serve several providers. It's safe for concurrent use.
type Injector struct {
	mu    sync.RWMutex
	rules []Entry // in the order set
}

// Entry is a rule with the error it injects and when.
type Entry struct {
	Rule   Rule
	Err    error
	Policy Policy
}

// NewInjector creates a new Injector.
func NewInjector() *Injector {
	return &Injector{}
}

// Set makes the calls rule matches fail with err whenever policy says so. It
// replaces what was set for the same rule.
func (inj *Injector) Set(rule Rule, err error, policy Policy) {
	inj.mu.Lock()
	defer inj.mu.Unlock()

	e := Entry{Rule: rule, Err: err, Policy: policy}

	if i := inj.find(rule); i >= 0 {
		inj.rules[i] = e
	} else {
		inj.rules = append(inj.rules, e)
	}
}

// Remove removes what was set for rule.
func (inj *Injector) Remove(rule Rule) {
	inj.mu.Lock()
	defer inj.mu.Unlock()

	if i := inj.find(rule); i >= 0 {
		inj.rules = slices.Delete(inj.rules, i, i+1)
	}
}

func (inj *Injector) find(rule Rule) int {
	return slices.IndexFunc(inj.rules, func(e Entry) bool { return e.Rule == rule })
}

// RemoveMatching removes every rule whose fields equal the ones set in filter
// and returns how many it removed. A zero filter removes them all.
func (inj *Injector) RemoveMatching(filter Rule) int {
	inj.mu.Lock()
	defer inj.mu.Unlock()

	before := len(inj.rules)
	inj.rules = slices.DeleteFunc(inj.rules, func(e Entry) bool { return filter.covers(e.Rule) })

	return before - len(inj.rules)
}

// Rules returns what is set, in the order rules are asked.
func (inj *Injector) Rules() []Entry {
	inj.mu.RLock()
	defer inj.mu.RUnlock()

	return slices.Clone(inj.rules)
}

// Stage places the injector at the innermost stage, so recorders and metrics
// see the errors it injects.
func (*Injector) Stage() config.Stage { return config.StageFault }

// Intercept returns the injected error instead of calling the provider, or lets
// the call through. A method with no error result cannot fail, so it is left
// alone and no policy counts it.
func (inj *Injector) Intercept(ctx context.Context, c *config.Call, next func(context.Context) error) error {
	if !c.CanFail {
		return next(ctx)
	}

	if err := inj.Check(c); err != nil {
		return err
	}

	return next(ctx)
}

// Check returns the error to inject into c, or nil. Rules are asked in the order
// they were set; the first that matches c and whose policy fires wins, and the
// policies after it don't count the call.
func (inj *Injector) Check(c *config.Call) error {
	inj.mu.RLock()
	defer inj.mu.RUnlock()

	for _, e := range inj.rules {
		if e.Rule.matches(c) && e.Policy.ShouldInject() {
			return e.Err
		}
	}

	return nil
}

// Reset removes all rules.
func (inj *Injector) Reset() {
	inj.mu.Lock()
	defer inj.mu.Unlock()

	inj.rules = nil
}
