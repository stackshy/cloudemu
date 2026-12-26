package elbv2

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"sync"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	serverlessdriver "github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

type fakeInstances map[string]string // id -> state

func (f fakeInstances) DescribeInstances(
	_ context.Context, ids []string, _ []computedriver.DescribeFilter, _ ...computedriver.DescribeInstancesOptions,
) ([]computedriver.Instance, error) {
	out := make([]computedriver.Instance, 0, len(ids))

	for _, id := range ids {
		state, ok := f[id]
		if !ok {
			return nil, errors.New("not found")
		}

		out = append(out, computedriver.Instance{ID: id, State: state})
	}

	return out, nil
}

type fakeFunctions map[string]bool

func (f fakeFunctions) GetFunction(_ context.Context, name string) (*serverlessdriver.FunctionInfo, error) {
	if !f[name] {
		return nil, errors.New("not found")
	}

	return &serverlessdriver.FunctionInfo{}, nil
}

func newTargetTG(t *testing.T, m *Mock, name, targetType, protocol string) string {
	t.Helper()

	tg, err := m.CreateTargetGroup(context.Background(), driver.TargetGroupConfig{
		Name: name, Protocol: protocol, Port: 80, VPCID: "vpc-1", TargetType: targetType,
	})
	requireNoError(t, err)

	return tg.ARN
}

func TestRegisterTargetsInstanceValidation(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	m.SetInstanceResolver(fakeInstances{"i-run": "running", "i-run2": "running", "i-stop": "stopped"})
	tgARN := newTargetTG(t, m, "tg", "instance", "HTTP")

	err := m.RegisterTargets(ctx, tgARN, []driver.Target{{ID: "i-nope", Port: 80}})
	if cerrors.ReasonOf(err) != driver.ELBReasonInvalidTarget || !strings.Contains(err.Error(), "i-nope") {
		t.Fatalf("nonexistent instance: err = %v, want InvalidTarget naming i-nope", err)
	}

	err = m.RegisterTargets(ctx, tgARN, []driver.Target{{ID: "i-stop"}})
	if cerrors.ReasonOf(err) != driver.ELBReasonInvalidTarget || !strings.Contains(err.Error(), "i-stop") {
		t.Fatalf("stopped instance: err = %v, want InvalidTarget naming i-stop", err)
	}

	// A batch with one bad target registers nothing.
	err = m.RegisterTargets(ctx, tgARN, []driver.Target{{ID: "i-run"}, {ID: "i-nope"}})
	if cerrors.ReasonOf(err) != driver.ELBReasonInvalidTarget {
		t.Fatalf("mixed batch: err = %v, want InvalidTarget", err)
	}

	health, err := m.DescribeTargetHealth(ctx, tgARN)
	requireNoError(t, err)

	if len(health) != 0 {
		t.Fatalf("mixed batch registered %d targets, want 0", len(health))
	}

	requireNoError(t, m.RegisterTargets(ctx, tgARN, []driver.Target{{ID: "i-run"}, {ID: "i-run2"}}))
}

func TestRegisterTargetsUnwiredResolverSkipsInstanceCheck(t *testing.T) {
	m := newTestMock()
	tgARN := newTargetTG(t, m, "tg", "instance", "HTTP")

	requireNoError(t, m.RegisterTargets(context.Background(), tgARN, []driver.Target{{ID: "i-anything"}}))
}

func TestRegisterTargetsIPValidation(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	tgARN := newTargetTG(t, m, "tg", "ip", "HTTP")

	for _, id := range []string{"not-an-ip", "8.8.8.8"} {
		if err := m.RegisterTargets(ctx, tgARN, []driver.Target{{ID: id}}); cerrors.ReasonOf(err) != driver.ELBReasonInvalidTarget {
			t.Fatalf("ip %q: err = %v, want InvalidTarget", id, err)
		}
	}

	for _, tgt := range []driver.Target{
		{ID: "10.0.1.5"}, {ID: "172.16.0.9"}, {ID: "192.168.1.1"}, {ID: "100.64.0.1"},
		{ID: "8.8.8.8", AvailabilityZone: "all"},
	} {
		requireNoError(t, m.RegisterTargets(ctx, tgARN, []driver.Target{tgt}))
	}
}

func TestRegisterTargetsLambdaValidation(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	m.SetFunctionResolver(fakeFunctions{"fn": true})
	tgARN := newTargetTG(t, m, "tg", "lambda", "")

	const fnARN = "arn:aws:lambda:us-east-1:123456789012:function:fn"

	if err := m.RegisterTargets(ctx, tgARN, []driver.Target{{ID: "arn:aws:lambda:us-east-1:123456789012:function:gone"}}); cerrors.ReasonOf(err) != driver.ELBReasonInvalidTarget {
		t.Fatalf("missing function: err = %v, want InvalidTarget", err)
	}

	if err := m.RegisterTargets(ctx, tgARN, []driver.Target{{ID: "fn"}}); cerrors.ReasonOf(err) != driver.ELBReasonInvalidTarget {
		t.Fatalf("non-ARN id: err = %v, want InvalidTarget", err)
	}

	if err := m.RegisterTargets(ctx, tgARN, []driver.Target{{ID: fnARN}, {ID: fnARN + ":v2"}}); cerrors.ReasonOf(err) != driver.ELBReasonTooManyTargets {
		t.Fatalf("two lambda targets: err = %v, want TooManyTargets", err)
	}

	requireNoError(t, m.RegisterTargets(ctx, tgARN, []driver.Target{{ID: fnARN}}))
}

func TestRegisterTargetsALBValidation(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	lb := createTestLB(m)
	tgARN := newTargetTG(t, m, "tg", "alb", "TCP")

	if err := m.RegisterTargets(ctx, tgARN, []driver.Target{{ID: "arn:aws:elasticloadbalancing:us-east-1:1:loadbalancer/app/x/y"}}); cerrors.ReasonOf(err) != driver.ELBReasonInvalidTarget {
		t.Fatalf("missing ALB: err = %v, want InvalidTarget", err)
	}

	requireNoError(t, m.RegisterTargets(ctx, tgARN, []driver.Target{{ID: lb.ARN, Port: 80}}))
}

func TestRegisterTargetsConcurrentWithValidation(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	m.SetInstanceResolver(fakeInstances{"i-run": "running"})
	tgARN := newTargetTG(t, m, "tg", "instance", "HTTP")

	var wg sync.WaitGroup

	for i := 0; i < 20; i++ {
		wg.Add(2)

		go func() {
			defer wg.Done()

			_ = m.RegisterTargets(ctx, tgARN, []driver.Target{{ID: "i-run", Port: 80}})
		}()

		go func() {
			defer wg.Done()

			if err := m.RegisterTargets(ctx, tgARN, []driver.Target{{ID: "i-bad"}}); cerrors.ReasonOf(err) != driver.ELBReasonInvalidTarget {
				t.Errorf("err = %v, want InvalidTarget", err)
			}
		}()
	}

	wg.Wait()

	health, err := m.DescribeTargetHealth(ctx, tgARN)
	requireNoError(t, err)

	if len(health) != 1 {
		t.Fatalf("registered %d targets, want 1", len(health))
	}
}

var (
	listenerARNRe = regexp.MustCompile(`^arn:aws:elasticloadbalancing:us-east-1:123456789012:listener/(app|net)/([^/]+)/([0-9a-f]{16})/[0-9a-f]{16}$`)
	ruleARNRe     = regexp.MustCompile(`^arn:aws:elasticloadbalancing:us-east-1:123456789012:listener-rule/(app|net)/([^/]+)/[0-9a-f]{16}/[0-9a-f]{16}/[0-9a-f]{16}$`)
)

func TestListenerAndRuleARNFormat(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	lb := createTestLB(m)
	tg := createTestTG(m)

	li, err := m.CreateListener(ctx, driver.ListenerConfig{LBARN: lb.ARN, Protocol: "HTTP", Port: 80, TargetGroupARN: tg.ARN})
	requireNoError(t, err)

	match := listenerARNRe.FindStringSubmatch(li.ARN)
	if match == nil || match[1] != "app" || match[2] != "my-lb" || !strings.HasSuffix(lb.ARN, "/"+match[3]) {
		t.Fatalf("listener ARN %q does not carry app/<lb>/<lb-id>/<16hex>", li.ARN)
	}

	rule, err := m.CreateRule(ctx, driver.RuleConfig{
		ListenerARN: li.ARN, Priority: 1,
		Conditions: []driver.RuleCondition{{Field: "path-pattern", Values: []string{"/x"}}},
		Actions:    []driver.RuleAction{{Type: "forward", TargetGroupARN: tg.ARN}},
	})
	requireNoError(t, err)

	if !ruleARNRe.MatchString(rule.ARN) || !strings.Contains(rule.ARN, strings.TrimPrefix(li.ARN[strings.Index(li.ARN, ":listener/")+1:], "listener/")) {
		t.Fatalf("rule ARN %q does not extend listener ARN %q", rule.ARN, li.ARN)
	}

	nlb, err := m.CreateLoadBalancer(ctx, driver.LBConfig{Name: "my-nlb", Type: "network"})
	requireNoError(t, err)

	nl, err := m.CreateListener(ctx, driver.ListenerConfig{LBARN: nlb.ARN, Protocol: "TCP", Port: 80, TargetGroupARN: tg.ARN})
	requireNoError(t, err)

	if m := listenerARNRe.FindStringSubmatch(nl.ARN); m == nil || m[1] != "net" {
		t.Fatalf("NLB listener ARN %q does not carry net/", nl.ARN)
	}
}

// TestOldFormatListenerARNsStillResolve pins that listeners and rules stored
// under the pre-fix ARN shape (listener/<lb>/<id>) survive a snapshot restore
// and stay describable and deletable.
func TestOldFormatListenerARNsStillResolve(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()
	lb := createTestLB(src)
	tg := createTestTG(src)

	oldListener := "arn:aws:elasticloadbalancing:us-east-1:123456789012:listener/my-lb/abcd1234"
	oldRule := "arn:aws:elasticloadbalancing:us-east-1:123456789012:listener-rule/my-lb/abcd1234/ef567890"

	src.listeners.Set(oldListener, driver.ListenerInfo{
		ARN: oldListener, LBARN: lb.ARN, Protocol: "HTTPS", Port: 443, SslPolicy: "ELBSecurityPolicy-Retired-1999", Certificates: testCerts,
		DefaultActions: []driver.RuleAction{{Type: "forward", TargetGroupARN: tg.ARN}},
	})
	src.rules.Set(oldRule, driver.RuleInfo{ARN: oldRule, ListenerARN: oldListener, Priority: 5})

	data, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	requireNoError(t, err)

	dst := newTestMock()
	requireNoError(t, dst.Restore(ctx, data))

	listeners, err := dst.DescribeListeners(ctx, lb.ARN)
	requireNoError(t, err)

	if len(listeners) != 1 || listeners[0].ARN != oldListener || listeners[0].SslPolicy != "ELBSecurityPolicy-Retired-1999" {
		t.Fatalf("restored listeners = %+v, want the old-format listener with its stored SslPolicy", listeners)
	}

	// Changing something other than the policy must not trip catalog validation.
	requireNoError(t, dst.ModifyListener(ctx, driver.ModifyListenerInput{ListenerARN: oldListener, Port: 8443}))

	rules, err := dst.DescribeRules(ctx, oldListener)
	requireNoError(t, err)

	if len(rules) != 1 || rules[0].ARN != oldRule {
		t.Fatalf("restored rules = %+v, want the old-format rule", rules)
	}

	requireNoError(t, dst.DeleteRule(ctx, oldRule))
	requireNoError(t, dst.DeleteListener(ctx, oldListener))
}

func TestLoadBalancerDNSName(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	cases := []struct {
		cfg driver.LBConfig
		re  string
	}{
		{driver.LBConfig{Name: "web", Type: "application", Scheme: "internet-facing"}, `^web-\d{10}\.us-east-1\.elb\.amazonaws\.com$`},
		{driver.LBConfig{Name: "int", Type: "application", Scheme: "internal"}, `^internal-int-\d{10}\.us-east-1\.elb\.amazonaws\.com$`},
		{driver.LBConfig{Name: "net", Type: "network", Scheme: "internet-facing"}, `^net-[0-9a-f]{16}\.elb\.us-east-1\.amazonaws\.com$`},
		{driver.LBConfig{Name: "netint", Type: "network", Scheme: "internal"}, `^netint-[0-9a-f]{16}\.elb\.us-east-1\.amazonaws\.com$`},
	}

	for _, tc := range cases {
		lb, err := m.CreateLoadBalancer(ctx, tc.cfg)
		requireNoError(t, err)

		if !regexp.MustCompile(tc.re).MatchString(lb.DNSName) {
			t.Fatalf("%s DNS name %q does not match %s", tc.cfg.Name, lb.DNSName, tc.re)
		}
	}
}
