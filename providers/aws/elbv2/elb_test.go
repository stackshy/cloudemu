package elbv2

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

func newTestMock() *Mock {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(fc), config.WithRegion("us-east-1"), config.WithAccountID("123456789012"))
	return New(opts)
}

// testCerts is a single default certificate for HTTPS and TLS listeners.
//
//nolint:gochecknoglobals // shared read-only test fixture.
var testCerts = []driver.Certificate{{CertificateArn: "arn:aws:acm:us-east-1:123456789012:certificate/test", IsDefault: true}}

func createTestLB(m *Mock) *driver.LBInfo {
	info, _ := m.CreateLoadBalancer(context.Background(), driver.LBConfig{
		Name:    "my-lb",
		Type:    "application",
		Scheme:  "internet-facing",
		Subnets: []string{"subnet-1", "subnet-2"},
		Tags:    map[string]string{"env": "test"},
	})
	return info
}

func createTestTG(m *Mock) *driver.TargetGroupInfo {
	info, _ := m.CreateTargetGroup(context.Background(), driver.TargetGroupConfig{
		Name:       "my-tg",
		Protocol:   "HTTP",
		Port:       80,
		VPCID:      "vpc-1",
		HealthPath: "/health",
	})
	return info
}

func TestCreateLoadBalancer(t *testing.T) {
	tests := []struct {
		name      string
		cfg       driver.LBConfig
		expectErr bool
	}{
		{
			name: "success",
			cfg:  driver.LBConfig{Name: "my-lb", Type: "application", Scheme: "internet-facing"},
		},
		{name: "empty name", cfg: driver.LBConfig{}, expectErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMock()
			info, err := m.CreateLoadBalancer(context.Background(), tc.cfg)
			assertError(t, err, tc.expectErr)

			if tc.expectErr {
				return
			}

			assertNotEmpty(t, info.ID)
			assertNotEmpty(t, info.ARN)
			assertNotEmpty(t, info.DNSName)
			assertEqual(t, "my-lb", info.Name)
			// Async settling is opt-in; with the default options a new load
			// balancer reports its terminal state immediately.
			assertEqual(t, "active", info.State)
		})
	}
}

func TestDeleteLoadBalancer(t *testing.T) {
	m := newTestMock()
	lb := createTestLB(m)

	requireNoError(t, m.DeleteLoadBalancer(context.Background(), lb.ARN))

	// DeleteLoadBalancer is idempotent: deleting an already-deleted or
	// never-existent load balancer succeeds.
	requireNoError(t, m.DeleteLoadBalancer(context.Background(), lb.ARN))
	requireNoError(t, m.DeleteLoadBalancer(context.Background(), "arn:nope"))
}

func TestDescribeLoadBalancers(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	lb := createTestLB(m)

	t.Run("all", func(t *testing.T) {
		lbs, err := m.DescribeLoadBalancers(ctx, nil)
		requireNoError(t, err)
		assertEqual(t, 1, len(lbs))
	})

	t.Run("by ARN", func(t *testing.T) {
		lbs, err := m.DescribeLoadBalancers(ctx, []string{lb.ARN})
		requireNoError(t, err)
		assertEqual(t, 1, len(lbs))
	})

	// Real ELBv2 answers LoadBalancerNotFound when an explicitly named ARN does
	// not exist, rather than quietly returning an empty list. Callers waiting
	// for a delete to settle poll this until it errors, so the empty-list
	// answer left them polling to their timeout over a load balancer that was
	// already gone.
	t.Run("not found", func(t *testing.T) {
		if _, err := m.DescribeLoadBalancers(ctx, []string{"arn:nope"}); err == nil {
			t.Fatal("describing an unknown ARN should report LoadBalancerNotFound")
		}
	})
}

func TestCreateTargetGroup(t *testing.T) {
	tests := []struct {
		name      string
		cfg       driver.TargetGroupConfig
		expectErr bool
	}{
		{
			name: "success",
			cfg:  driver.TargetGroupConfig{Name: "tg1", Protocol: "HTTP", Port: 80, VPCID: "vpc-1"},
		},
		{name: "empty name", cfg: driver.TargetGroupConfig{}, expectErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMock()
			info, err := m.CreateTargetGroup(context.Background(), tc.cfg)
			assertError(t, err, tc.expectErr)

			if tc.expectErr {
				return
			}

			assertNotEmpty(t, info.ARN)
			assertEqual(t, "tg1", info.Name)
			assertEqual(t, "HTTP", info.Protocol)
			assertEqual(t, 80, info.Port)
		})
	}
}

func TestDeleteTargetGroup(t *testing.T) {
	m := newTestMock()
	tg := createTestTG(m)

	requireNoError(t, m.DeleteTargetGroup(context.Background(), tg.ARN))
	// DeleteTargetGroup is idempotent: deleting again, and deleting an ARN that
	// never existed, both succeed (real ELBv2's only delete error is ResourceInUse).
	requireNoError(t, m.DeleteTargetGroup(context.Background(), tg.ARN))
	requireNoError(t, m.DeleteTargetGroup(context.Background(), "arn:nope"))
}

func TestDescribeTargetGroups(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	tg := createTestTG(m)

	t.Run("all", func(t *testing.T) {
		tgs, err := m.DescribeTargetGroups(ctx, nil)
		requireNoError(t, err)
		assertEqual(t, 1, len(tgs))
	})

	t.Run("by ARN", func(t *testing.T) {
		tgs, err := m.DescribeTargetGroups(ctx, []string{tg.ARN})
		requireNoError(t, err)
		assertEqual(t, 1, len(tgs))
	})
}

func TestCreateListener(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	lb := createTestLB(m)
	tg := createTestTG(m)

	t.Run("success", func(t *testing.T) {
		li, err := m.CreateListener(ctx, driver.ListenerConfig{
			LBARN:          lb.ARN,
			Protocol:       "HTTP",
			Port:           80,
			DefaultActions: []driver.RuleAction{{Type: "forward", TargetGroupARN: tg.ARN}},
		})
		requireNoError(t, err)
		assertNotEmpty(t, li.ARN)
		assertEqual(t, lb.ARN, li.LBARN)
		assertEqual(t, 80, li.Port)
	})

	t.Run("LB not found", func(t *testing.T) {
		_, err := m.CreateListener(ctx, driver.ListenerConfig{
			LBARN: "arn:nope", Protocol: "HTTP", Port: 80,
		})
		assertError(t, err, true)
	})
}

func TestDeleteListener(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	lb := createTestLB(m)
	li, _ := m.CreateListener(ctx, driver.ListenerConfig{
		LBARN: lb.ARN, Protocol: "HTTP", Port: 80,
	})

	requireNoError(t, m.DeleteListener(ctx, li.ARN))
	assertError(t, m.DeleteListener(ctx, "arn:nope"), true)
}

func TestDeleteListenerCascadesRules(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	lb := createTestLB(m)

	victim, _ := m.CreateListener(ctx, driver.ListenerConfig{LBARN: lb.ARN, Protocol: "HTTP", Port: 80})
	survivor, _ := m.CreateListener(ctx, driver.ListenerConfig{
		LBARN: lb.ARN, Protocol: "HTTPS", Port: 443, Certificates: testCerts,
	})

	_, _ = m.CreateRule(ctx, driver.RuleConfig{ListenerARN: victim.ARN, Priority: 10})
	_, _ = m.CreateRule(ctx, driver.RuleConfig{ListenerARN: victim.ARN, Priority: 20})
	_, _ = m.CreateRule(ctx, driver.RuleConfig{ListenerARN: survivor.ARN, Priority: 10})

	requireNoError(t, m.DeleteListener(ctx, victim.ARN))

	// The victim's rules are gone with it: DescribeRules on the deleted listener
	// is ListenerNotFound, so no orphaned rule remains queryable.
	_, err := m.DescribeRules(ctx, victim.ARN)
	assertError(t, err, true)

	// The sibling listener's rule is untouched (default rule + the one created).
	survivorRules, err := m.DescribeRules(ctx, survivor.ARN)
	requireNoError(t, err)
	assertEqual(t, 1, len(survivorRules))
}

func TestDescribeListeners(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	lb := createTestLB(m)
	_, _ = m.CreateListener(ctx, driver.ListenerConfig{
		LBARN: lb.ARN, Protocol: "HTTP", Port: 80,
	})
	_, _ = m.CreateListener(ctx, driver.ListenerConfig{
		LBARN: lb.ARN, Protocol: "HTTPS", Port: 443, Certificates: testCerts,
	})

	t.Run("success", func(t *testing.T) {
		listeners, err := m.DescribeListeners(ctx, lb.ARN)
		requireNoError(t, err)
		assertEqual(t, 2, len(listeners))
	})

	t.Run("LB not found", func(t *testing.T) {
		_, err := m.DescribeListeners(ctx, "arn:nope")
		assertError(t, err, true)
	})
}

func TestDeleteLoadBalancerCascadesListeners(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	lb := createTestLB(m)
	_, _ = m.CreateListener(ctx, driver.ListenerConfig{
		LBARN: lb.ARN, Protocol: "HTTP", Port: 80,
	})

	requireNoError(t, m.DeleteLoadBalancer(ctx, lb.ARN))

	// Listeners should also be deleted - but we can't describe them without the LB.
	// Just verify LB is gone.
	lbs, _ := m.DescribeLoadBalancers(ctx, []string{lb.ARN})
	assertEqual(t, 0, len(lbs))
}

func TestDeleteLoadBalancerDeletionProtection(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	lb := createTestLB(m)

	requireNoError(t, m.PutLBAttributes(ctx, lb.ARN, driver.LBAttributes{DeletionProtection: true}))

	// A protected load balancer cannot be deleted.
	assertError(t, m.DeleteLoadBalancer(ctx, lb.ARN), true)

	lbs, _ := m.DescribeLoadBalancers(ctx, []string{lb.ARN})
	assertEqual(t, 1, len(lbs))

	// Clearing the flag lets the delete through.
	requireNoError(t, m.PutLBAttributes(ctx, lb.ARN, driver.LBAttributes{DeletionProtection: false}))
	requireNoError(t, m.DeleteLoadBalancer(ctx, lb.ARN))
}

func TestDeleteLoadBalancerCascadesRulesAndAttributes(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	lb := createTestLB(m)
	tg := createTestTG(m)

	li, err := m.CreateListener(ctx, driver.ListenerConfig{LBARN: lb.ARN, Protocol: "HTTP", Port: 80})
	requireNoError(t, err)

	_, err = m.CreateRule(ctx, driver.RuleConfig{
		ListenerARN: li.ARN,
		Priority:    10,
		Conditions:  []driver.RuleCondition{{Field: "path-pattern", Values: []string{"/*"}}},
		Actions:     []driver.RuleAction{{Type: "forward", TargetGroupARN: tg.ARN}},
	})
	requireNoError(t, err)

	requireNoError(t, m.PutLBAttributes(ctx, lb.ARN, driver.LBAttributes{IdleTimeout: 120}))
	requireNoError(t, m.DeleteLoadBalancer(ctx, lb.ARN))

	// The rule under the deleted listener must be gone (no orphan leak); the
	// listener no longer exists, so DescribeRules reports ListenerNotFound.
	_, err = m.DescribeRules(ctx, li.ARN)
	assertError(t, err, true)

	// Deleting the target group must now succeed: no rule still references it.
	requireNoError(t, m.DeleteTargetGroup(ctx, tg.ARN))
}

func TestRegisterTargets(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	tg := createTestTG(m)

	t.Run("success", func(t *testing.T) {
		err := m.RegisterTargets(ctx, tg.ARN, []driver.Target{
			{ID: "i-1", Port: 80},
			{ID: "i-2", Port: 80},
		})
		requireNoError(t, err)

		health, err := m.DescribeTargetHealth(ctx, tg.ARN)
		requireNoError(t, err)
		assertEqual(t, 2, len(health))
	})

	t.Run("TG not found", func(t *testing.T) {
		err := m.RegisterTargets(ctx, "arn:nope", nil)
		assertError(t, err, true)
	})
}

func TestDeregisterTargets(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	tg := createTestTG(m)
	_ = m.RegisterTargets(ctx, tg.ARN, []driver.Target{{ID: "i-1", Port: 80}, {ID: "i-2", Port: 80}})

	t.Run("success by exact (id, port)", func(t *testing.T) {
		err := m.DeregisterTargets(ctx, tg.ARN, []driver.Target{{ID: "i-1", Port: 80}})
		requireNoError(t, err)

		health, _ := m.DescribeTargetHealth(ctx, tg.ARN)
		assertEqual(t, 1, len(health))
	})

	t.Run("success by id alone when unambiguous", func(t *testing.T) {
		// A caller that omits Port (the common case: RegisterTargets docs
		// Example 1 registers and deregisters by ID alone) can still
		// deregister as long as that ID has exactly one registered port.
		err := m.DeregisterTargets(ctx, tg.ARN, []driver.Target{{ID: "i-2"}})
		requireNoError(t, err)

		health, _ := m.DescribeTargetHealth(ctx, tg.ARN)
		assertEqual(t, 0, len(health))
	})

	t.Run("id alone is a no-op when ambiguous across ports", func(t *testing.T) {
		// DeregisterTargets docs: "If you specified a port override when you
		// registered a target, you must specify both the target ID and the
		// port when you deregister it." Two ports for the same ID must not
		// be collapsed by an unqualified ID.
		_ = m.RegisterTargets(ctx, tg.ARN, []driver.Target{{ID: "i-3", Port: 80}, {ID: "i-3", Port: 766}})

		err := m.DeregisterTargets(ctx, tg.ARN, []driver.Target{{ID: "i-3"}})
		requireNoError(t, err)

		health, _ := m.DescribeTargetHealth(ctx, tg.ARN)
		assertEqual(t, 2, len(health))
	})

	t.Run("TG not found", func(t *testing.T) {
		err := m.DeregisterTargets(ctx, "arn:nope", nil)
		assertError(t, err, true)
	})
}

func TestDescribeTargetHealth(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	tg := createTestTG(m)
	_ = m.RegisterTargets(ctx, tg.ARN, []driver.Target{{ID: "i-1", Port: 80}})

	t.Run("unused until a listener forwards to the TG", func(t *testing.T) {
		// The TG here is attached to no load balancer, so real ELBv2 reports
		// every target as unused / Target.NotInUse rather than advancing.
		health, err := m.DescribeTargetHealth(ctx, tg.ARN)
		requireNoError(t, err)
		assertEqual(t, 1, len(health))
		assertEqual(t, "unused", health[0].State)
		assertEqual(t, "Target.NotInUse", health[0].Reason)
	})

	t.Run("TG not found", func(t *testing.T) {
		_, err := m.DescribeTargetHealth(ctx, "arn:nope")
		assertError(t, err, true)
	})
}

// TestCreateLoadBalancerSettlesProvisioningToActive verifies the AWS-realistic
// provisioning->active transition when async settling is enabled: a new load
// balancer is observed as "provisioning" until the settle window elapses, then
// "active". The transition is driven purely by the clock: no wall-clock sleep.
func TestCreateLoadBalancerSettlesProvisioningToActive(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(fc), config.WithAsyncSettle(),
		config.WithRegion("us-east-1"), config.WithAccountID("123456789012"))
	m := New(opts)
	ctx := context.Background()

	lb, err := m.CreateLoadBalancer(ctx, driver.LBConfig{Name: "my-lb", Type: "application"})
	requireNoError(t, err)
	assertEqual(t, "provisioning", lb.State)

	// Still provisioning before the window elapses.
	got, err := m.DescribeLoadBalancers(ctx, []string{lb.ARN})
	requireNoError(t, err)
	assertEqual(t, "provisioning", got[0].State)

	// Advancing the clock past the settle window transitions it to active.
	fc.Advance(5 * time.Second)
	got, err = m.DescribeLoadBalancers(ctx, []string{lb.ARN})
	requireNoError(t, err)
	assertEqual(t, "active", got[0].State)
}

// newAsyncTestMock returns a Mock with AsyncSettle enabled and the FakeClock
// the test controls, for exercising the target-health settle windows below.
func newAsyncTestMock() (*Mock, *config.FakeClock) {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(fc), config.WithAsyncSettle(),
		config.WithRegion("us-east-1"), config.WithAccountID("123456789012"))

	return New(opts), fc
}

// attachListener creates a load balancer and a listener forwarding to tg, so
// tg's targets are "in use" and begin health checking.
func attachListener(t *testing.T, m *Mock, tg *driver.TargetGroupInfo) {
	t.Helper()

	lb := createTestLB(m)
	_, err := m.CreateListener(context.Background(), driver.ListenerConfig{
		LBARN: lb.ARN, Protocol: "HTTP", Port: 80,
		DefaultActions: []driver.RuleAction{{Type: "forward", TargetGroupARN: tg.ARN}},
	})
	requireNoError(t, err)
}

// TestRegisterTargetsSettlesInitialToHealthy verifies the AWS-realistic
// initial->healthy transition when async settling is enabled: a freshly
// registered target is observed as "initial" until the settle window
// elapses, then "healthy". Driven purely by the clock, no wall-clock sleep.
func TestRegisterTargetsSettlesInitialToHealthy(t *testing.T) {
	m, fc := newAsyncTestMock()
	ctx := context.Background()
	tg := createTestTG(m)
	attachListener(t, m, tg)

	requireNoError(t, m.RegisterTargets(ctx, tg.ARN, []driver.Target{{ID: "i-1", Port: 80}}))

	health, err := m.DescribeTargetHealth(ctx, tg.ARN)
	requireNoError(t, err)
	assertEqual(t, "initial", health[0].State)
	assertEqual(t, "Elb.RegistrationInProgress", health[0].Reason)

	fc.Advance(5 * time.Second)

	health, err = m.DescribeTargetHealth(ctx, tg.ARN)
	requireNoError(t, err)
	assertEqual(t, "healthy", health[0].State)
	assertEqual(t, "", health[0].Reason)
}

// TestRegisterTargetsBeforeListenerAttachArmsOnAttach is the regression case
// for a common IaC ordering: aws_lb_target_group_attachment applied before
// the listener/rule that routes to it is wired up. A target registered on a
// target group with no listener must not start its initial->healthy settle
// window at registration time: real ELBv2 only begins health checking once
// the group is referenced by a listener, so time passing while the group sits
// unattached must not count toward the window. Advancing the clock well past
// the settle duration BEFORE attaching a listener, then attaching, must still
// observe "initial" on the next Describe, since the window starts from the
// attach (first-referenced-observation) point, not from registration.
func TestRegisterTargetsBeforeListenerAttachArmsOnAttach(t *testing.T) {
	m, fc := newAsyncTestMock()
	ctx := context.Background()
	tg := createTestTG(m)

	requireNoError(t, m.RegisterTargets(ctx, tg.ARN, []driver.Target{{ID: "i-1", Port: 80}}))

	// No listener yet: unused, and the clock advancing must not arm anything.
	health, err := m.DescribeTargetHealth(ctx, tg.ARN)
	requireNoError(t, err)
	assertEqual(t, "unused", health[0].State)

	fc.Advance(10 * time.Second) // well past DefaultTargetHealthSettle (2s)

	// Now attach a listener. If the window had (incorrectly) started at
	// RegisterTargets time, it would already be elapsed and this describe
	// would report "healthy" immediately, never "initial".
	attachListener(t, m, tg)

	health, err = m.DescribeTargetHealth(ctx, tg.ARN)
	requireNoError(t, err)
	assertEqual(t, "initial", health[0].State)
	assertEqual(t, "Elb.RegistrationInProgress", health[0].Reason)

	// The window armed on attach; advancing past its duration now settles it.
	fc.Advance(3 * time.Second) // past DefaultTargetHealthSettle (2s)

	health, err = m.DescribeTargetHealth(ctx, tg.ARN)
	requireNoError(t, err)
	assertEqual(t, "healthy", health[0].State)
	assertEqual(t, "", health[0].Reason)
}

// TestDeregisterTargetsSettlesDrainingToRemoved verifies the AWS-realistic
// draining->removed transition when async settling is enabled: a
// deregistered target is observed as "draining" (Target.DeregistrationInProgress)
// until its deregistration-delay settle window elapses, then disappears from
// DescribeTargetHealth entirely.
func TestDeregisterTargetsSettlesDrainingToRemoved(t *testing.T) {
	m, fc := newAsyncTestMock()
	ctx := context.Background()
	tg := createTestTG(m)
	attachListener(t, m, tg)

	requireNoError(t, m.RegisterTargets(ctx, tg.ARN, []driver.Target{{ID: "i-1", Port: 80}}))
	fc.Advance(5 * time.Second) // settle to healthy first

	requireNoError(t, m.DeregisterTargets(ctx, tg.ARN, []driver.Target{{ID: "i-1", Port: 80}}))

	health, err := m.DescribeTargetHealth(ctx, tg.ARN)
	requireNoError(t, err)
	assertEqual(t, 1, len(health))
	assertEqual(t, "draining", health[0].State)
	assertEqual(t, "Target.DeregistrationInProgress", health[0].Reason)

	fc.Advance(5 * time.Second)

	health, err = m.DescribeTargetHealth(ctx, tg.ARN)
	requireNoError(t, err)
	assertEqual(t, 0, len(health))
}

// TestRegisterTargetsCancelsDraining verifies that re-registering a target
// that is currently draining cancels the drain and restarts it at "initial",
// matching real ELBv2: a target scaled back in before its deregistration
// delay elapsed rejoins service instead of being removed mid-drain.
func TestRegisterTargetsCancelsDraining(t *testing.T) {
	m, fc := newAsyncTestMock()
	ctx := context.Background()
	tg := createTestTG(m)
	attachListener(t, m, tg)

	requireNoError(t, m.RegisterTargets(ctx, tg.ARN, []driver.Target{{ID: "i-1", Port: 80}}))
	fc.Advance(5 * time.Second)
	requireNoError(t, m.DeregisterTargets(ctx, tg.ARN, []driver.Target{{ID: "i-1", Port: 80}}))

	health, err := m.DescribeTargetHealth(ctx, tg.ARN)
	requireNoError(t, err)
	assertEqual(t, "draining", health[0].State)

	requireNoError(t, m.RegisterTargets(ctx, tg.ARN, []driver.Target{{ID: "i-1", Port: 80}}))

	health, err = m.DescribeTargetHealth(ctx, tg.ARN)
	requireNoError(t, err)
	assertEqual(t, 1, len(health))
	assertEqual(t, "initial", health[0].State)

	// Advancing well past the (canceled) drain window must not remove it:
	// only the fresh registration's own window governs it now.
	fc.Advance(5 * time.Second)

	health, err = m.DescribeTargetHealth(ctx, tg.ARN)
	requireNoError(t, err)
	assertEqual(t, 1, len(health))
	assertEqual(t, "healthy", health[0].State)
}

// TestSetTargetHealthStopsAutoProgression verifies that an explicit
// SetTargetHealth call takes a target out of the automatic settle-driven
// lifecycle: it does not later flip to "healthy" or drain away on its own.
func TestSetTargetHealthStopsAutoProgression(t *testing.T) {
	m, fc := newAsyncTestMock()
	ctx := context.Background()
	tg := createTestTG(m)
	attachListener(t, m, tg)

	requireNoError(t, m.RegisterTargets(ctx, tg.ARN, []driver.Target{{ID: "i-1", Port: 80}}))
	requireNoError(t, m.SetTargetHealth(ctx, tg.ARN, "i-1", "unhealthy"))

	fc.Advance(10 * time.Second)

	health, err := m.DescribeTargetHealth(ctx, tg.ARN)
	requireNoError(t, err)
	assertEqual(t, 1, len(health))
	assertEqual(t, "unhealthy", health[0].State)
}

func TestSetTargetHealth(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	tg := createTestTG(m)
	_ = m.RegisterTargets(ctx, tg.ARN, []driver.Target{{ID: "i-1", Port: 80}})

	t.Run("success", func(t *testing.T) {
		err := m.SetTargetHealth(ctx, tg.ARN, "i-1", "healthy")
		requireNoError(t, err)

		health, _ := m.DescribeTargetHealth(ctx, tg.ARN)
		assertEqual(t, "healthy", health[0].State)
	})

	t.Run("target not found", func(t *testing.T) {
		err := m.SetTargetHealth(ctx, tg.ARN, "i-999", "healthy")
		assertError(t, err, true)
	})

	t.Run("TG not found", func(t *testing.T) {
		err := m.SetTargetHealth(ctx, "arn:nope", "i-1", "healthy")
		assertError(t, err, true)
	})
}

// TestRegisterTargetsSamePortOverride is the regression case for the
// target-health store overwriting a same-instance registration: AWS lets one
// instance ID be registered multiple times under different port overrides
// (RegisterTargets docs, "Register targets by instance ID using port
// overrides": the same instance is registered as Port=80 and Port=766 in one
// call), and both must coexist and be independently deregisterable.
func TestRegisterTargetsSamePortOverride(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	tg := createTestTG(m)

	err := m.RegisterTargets(ctx, tg.ARN, []driver.Target{
		{ID: "i-shared", Port: 80},
		{ID: "i-shared", Port: 766},
	})
	requireNoError(t, err)

	health, err := m.DescribeTargetHealth(ctx, tg.ARN)
	requireNoError(t, err)
	assertEqual(t, 2, len(health))

	ports := map[int]bool{}
	for _, th := range health {
		assertEqual(t, "i-shared", th.Target.ID)
		ports[th.Target.Port] = true
	}

	assertEqual(t, true, ports[80])
	assertEqual(t, true, ports[766])

	// Deregistering one port must leave the other target registered.
	err = m.DeregisterTargets(ctx, tg.ARN, []driver.Target{{ID: "i-shared", Port: 80}})
	requireNoError(t, err)

	health, err = m.DescribeTargetHealth(ctx, tg.ARN)
	requireNoError(t, err)
	assertEqual(t, 1, len(health))
	assertEqual(t, 766, health[0].Target.Port)
}

func TestCreateRule(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	lb := createTestLB(m)
	tg := createTestTG(m)
	li, _ := m.CreateListener(ctx, driver.ListenerConfig{
		LBARN: lb.ARN, Protocol: "HTTP", Port: 80,
		DefaultActions: []driver.RuleAction{{Type: "forward", TargetGroupARN: tg.ARN}},
	})

	t.Run("success", func(t *testing.T) {
		rule, err := m.CreateRule(ctx, driver.RuleConfig{
			ListenerARN: li.ARN,
			Priority:    10,
			Conditions:  []driver.RuleCondition{{Field: "path-pattern", Values: []string{"/api/*"}}},
			Actions:     []driver.RuleAction{{Type: "forward", TargetGroupARN: tg.ARN}},
		})
		requireNoError(t, err)
		assertNotEmpty(t, rule.ARN)
		assertEqual(t, li.ARN, rule.ListenerARN)
		assertEqual(t, 10, rule.Priority)
		assertEqual(t, false, rule.IsDefault)
	})

	t.Run("listener not found", func(t *testing.T) {
		_, err := m.CreateRule(ctx, driver.RuleConfig{ListenerARN: "arn:nope"})
		assertError(t, err, true)
	})
}

func TestDeleteRule(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	lb := createTestLB(m)
	li, _ := m.CreateListener(ctx, driver.ListenerConfig{
		LBARN: lb.ARN, Protocol: "HTTP", Port: 80,
	})
	rule, _ := m.CreateRule(ctx, driver.RuleConfig{
		ListenerARN: li.ARN, Priority: 10,
	})

	requireNoError(t, m.DeleteRule(ctx, rule.ARN))
	assertError(t, m.DeleteRule(ctx, "arn:nope"), true)
}

func TestDescribeRules(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	lb := createTestLB(m)
	tg := createTestTG(m)
	li, _ := m.CreateListener(ctx, driver.ListenerConfig{
		LBARN: lb.ARN, Protocol: "HTTP", Port: 80,
		DefaultActions: []driver.RuleAction{{Type: "forward", TargetGroupARN: tg.ARN}},
	})

	_, _ = m.CreateRule(ctx, driver.RuleConfig{
		ListenerARN: li.ARN, Priority: 10,
		Conditions: []driver.RuleCondition{{Field: "path-pattern", Values: []string{"/api/*"}}},
		Actions:    []driver.RuleAction{{Type: "forward", TargetGroupARN: tg.ARN}},
	})
	_, _ = m.CreateRule(ctx, driver.RuleConfig{
		ListenerARN: li.ARN, Priority: 20,
		Conditions: []driver.RuleCondition{{Field: "host-header", Values: []string{"example.com"}}},
		Actions:    []driver.RuleAction{{Type: "forward", TargetGroupARN: tg.ARN}},
	})

	t.Run("success", func(t *testing.T) {
		rules, err := m.DescribeRules(ctx, li.ARN)
		requireNoError(t, err)
		assertEqual(t, 2, len(rules))
	})

	t.Run("listener not found", func(t *testing.T) {
		_, err := m.DescribeRules(ctx, "arn:nope")
		assertError(t, err, true)
	})
}

func TestSetRulePrioritiesUniqueness(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	lb := createTestLB(m)
	li, _ := m.CreateListener(ctx, driver.ListenerConfig{LBARN: lb.ARN, Protocol: "HTTP", Port: 80})

	r1, _ := m.CreateRule(ctx, driver.RuleConfig{ListenerARN: li.ARN, Priority: 10})
	r2, _ := m.CreateRule(ctx, driver.RuleConfig{ListenerARN: li.ARN, Priority: 20})

	// Moving r2 onto r1's priority collides.
	_, err := m.SetRulePriorities(ctx, []driver.RulePriorityPair{{RuleARN: r2.ARN, Priority: 10}})
	assertError(t, err, true)

	// The rejected reorder left both priorities intact.
	rules, _ := m.DescribeRules(ctx, li.ARN)
	for _, r := range rules {
		switch r.ARN {
		case r1.ARN:
			assertEqual(t, 10, r.Priority)
		case r2.ARN:
			assertEqual(t, 20, r.Priority)
		}
	}

	// Swapping both at once (10<->20) is allowed: neither target is held by a
	// rule outside the batch.
	_, err = m.SetRulePriorities(ctx, []driver.RulePriorityPair{
		{RuleARN: r1.ARN, Priority: 20},
		{RuleARN: r2.ARN, Priority: 10},
	})
	requireNoError(t, err)
}

func TestModifyListener(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	lb := createTestLB(m)
	tg := createTestTG(m)
	li, _ := m.CreateListener(ctx, driver.ListenerConfig{
		LBARN: lb.ARN, Protocol: "HTTP", Port: 80,
		DefaultActions: []driver.RuleAction{{Type: "forward", TargetGroupARN: tg.ARN}},
	})

	t.Run("modify port", func(t *testing.T) {
		err := m.ModifyListener(ctx, driver.ModifyListenerInput{
			ListenerARN: li.ARN, Port: 8080,
		})
		requireNoError(t, err)

		listeners, _ := m.DescribeListeners(ctx, lb.ARN)
		assertEqual(t, 8080, listeners[0].Port)
	})

	t.Run("modify protocol", func(t *testing.T) {
		err := m.ModifyListener(ctx, driver.ModifyListenerInput{
			ListenerARN: li.ARN, Protocol: "HTTPS", Certificates: testCerts,
		})
		requireNoError(t, err)

		listeners, _ := m.DescribeListeners(ctx, lb.ARN)
		assertEqual(t, "HTTPS", listeners[0].Protocol)
	})

	t.Run("listener not found", func(t *testing.T) {
		err := m.ModifyListener(ctx, driver.ModifyListenerInput{ListenerARN: "arn:nope", Port: 80})
		assertError(t, err, true)
	})
}

func TestLBAttributes(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	lb := createTestLB(m)

	t.Run("default attributes", func(t *testing.T) {
		attrs, err := m.GetLBAttributes(ctx, lb.ARN)
		requireNoError(t, err)
		assertEqual(t, 60, attrs.IdleTimeout)
		assertEqual(t, false, attrs.DeletionProtection)
	})

	t.Run("put and get", func(t *testing.T) {
		err := m.PutLBAttributes(ctx, lb.ARN, driver.LBAttributes{
			IdleTimeout:        120,
			DeletionProtection: true,
			AccessLogsEnabled:  true,
			AccessLogsBucket:   "my-logs",
		})
		requireNoError(t, err)

		attrs, err := m.GetLBAttributes(ctx, lb.ARN)
		requireNoError(t, err)
		assertEqual(t, 120, attrs.IdleTimeout)
		assertEqual(t, true, attrs.DeletionProtection)
		assertEqual(t, true, attrs.AccessLogsEnabled)
		assertEqual(t, "my-logs", attrs.AccessLogsBucket)
	})

	t.Run("LB not found get", func(t *testing.T) {
		_, err := m.GetLBAttributes(ctx, "arn:nope")
		assertError(t, err, true)
	})

	t.Run("LB not found put", func(t *testing.T) {
		err := m.PutLBAttributes(ctx, "arn:nope", driver.LBAttributes{})
		assertError(t, err, true)
	})
}

func requireNoError(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func assertError(t *testing.T, err error, expectErr bool) {
	t.Helper()
	switch {
	case expectErr && err == nil:
		t.Fatal("expected error but got nil")
	case !expectErr && err != nil:
		t.Fatalf("unexpected error: %v", err)
	}
}

func assertEqual(t *testing.T, expected, actual any) {
	t.Helper()
	if expected != actual {
		t.Errorf("expected %v, got %v", expected, actual)
	}
}

func assertNotEmpty(t *testing.T, s string) {
	t.Helper()
	if s == "" {
		t.Error("expected non-empty string")
	}
}

// TestCreateDefaults: a load balancer without type and scheme is an
// internet-facing application load balancer.
func TestCreateDefaults(t *testing.T) {
	lb, err := newTestMock().CreateLoadBalancer(context.Background(), driver.LBConfig{Name: "plain"})
	requireNoError(t, err)
	assertEqual(t, "application", lb.Type)
	assertEqual(t, "internet-facing", lb.Scheme)
}

// TestDescribeByName: names and ARNs add up, and names that find nothing are
// not found instead of selecting everything.
func TestDescribeByName(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	a, err := m.CreateLoadBalancer(ctx, driver.LBConfig{Name: "a"})
	requireNoError(t, err)

	_, err = m.CreateLoadBalancer(ctx, driver.LBConfig{Name: "b"})
	requireNoError(t, err)

	lbs, err := m.DescribeLoadBalancersByName(ctx, []string{a.ARN}, []string{"gone", "b"})
	requireNoError(t, err)
	assertEqual(t, 2, len(lbs))

	_, err = m.DescribeLoadBalancersByName(ctx, nil, []string{"gone"})
	assertEqual(t, true, errors.IsNotFound(err))

	_, err = m.CreateTargetGroup(ctx, driver.TargetGroupConfig{Name: "t", Protocol: "HTTP", Port: 80})
	requireNoError(t, err)

	tgs, err := m.DescribeTargetGroupsByName(ctx, nil, []string{"t"})
	requireNoError(t, err)
	assertEqual(t, 1, len(tgs))

	_, err = m.DescribeTargetGroupsByName(ctx, nil, []string{"gone"})
	assertEqual(t, true, errors.IsNotFound(err))
}
