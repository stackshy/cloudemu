package elbv2

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

func TestDescribeSSLPolicies(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	all, err := m.DescribeSSLPolicies(ctx, nil, "")
	requireNoError(t, err)

	if len(all) < 40 {
		t.Fatalf("catalog has %d policies, want the full documented set", len(all))
	}

	one, err := m.DescribeSSLPolicies(ctx, []string{"ELBSecurityPolicy-TLS13-1-2-2021-06"}, "")
	requireNoError(t, err)

	if len(one) != 1 || one[0].Protocols[0] != "TLSv1.3" || one[0].Protocols[1] != "TLSv1.2" || len(one[0].Ciphers) != 11 {
		t.Fatalf("TLS13-1-2-2021-06 = %+v, want TLSv1.3+TLSv1.2 and 11 ciphers", one)
	}

	if one[0].Ciphers[0].Priority != 1 || one[0].Ciphers[10].Priority != 11 {
		t.Fatalf("cipher priorities = %+v, want 1..11 in order", one[0].Ciphers)
	}

	nlb, err := m.DescribeSSLPolicies(ctx, nil, "network")
	requireNoError(t, err)

	if len(nlb) == 0 || len(nlb) >= len(all) {
		t.Fatalf("network policies = %d of %d, want a strict non-empty subset", len(nlb), len(all))
	}

	_, err = m.DescribeSSLPolicies(ctx, []string{"ELBSecurityPolicy-Nope"}, "")
	if cerrors.ReasonOf(err) != driver.ELBReasonSSLPolicyNotFound {
		t.Fatalf("unknown policy: err = %v, want SSLPolicyNotFound", err)
	}
}

func TestListenerSSLPolicyValidationAndDefault(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	lb := createTestLB(m)
	tg := createTestTG(m)

	cfg := driver.ListenerConfig{
		LBARN: lb.ARN, Protocol: "HTTPS", Port: 443, TargetGroupARN: tg.ARN, Certificates: testCerts,
	}

	cfg.SslPolicy = "ELBSecurityPolicy-Bogus"
	if _, err := m.CreateListener(ctx, cfg); cerrors.ReasonOf(err) != driver.ELBReasonSSLPolicyNotFound {
		t.Fatalf("bogus policy: err = %v, want SSLPolicyNotFound", err)
	}

	cfg.SslPolicy = ""

	li, err := m.CreateListener(ctx, cfg)
	requireNoError(t, err)

	if li.SslPolicy != "ELBSecurityPolicy-2016-08" {
		t.Fatalf("default SslPolicy = %q, want ELBSecurityPolicy-2016-08", li.SslPolicy)
	}

	err = m.ModifyListener(ctx, driver.ModifyListenerInput{ListenerARN: li.ARN, SslPolicy: "nope"})
	if cerrors.ReasonOf(err) != driver.ELBReasonSSLPolicyNotFound {
		t.Fatalf("modify with bogus policy: err = %v, want SSLPolicyNotFound", err)
	}

	requireNoError(t, m.ModifyListener(ctx, driver.ModifyListenerInput{
		ListenerARN: li.ARN, SslPolicy: "ELBSecurityPolicy-TLS13-1-2-2021-06",
	}))

	httpListener, err := m.CreateListener(ctx, driver.ListenerConfig{LBARN: lb.ARN, Protocol: "HTTP", Port: 80, TargetGroupARN: tg.ARN})
	requireNoError(t, err)

	if httpListener.SslPolicy != "" {
		t.Fatalf("HTTP listener SslPolicy = %q, want empty", httpListener.SslPolicy)
	}
}

func TestDescribeAccountLimits(t *testing.T) {
	limits, err := newTestMock().DescribeAccountLimits(context.Background())
	requireNoError(t, err)

	got := map[string]string{}
	for _, l := range limits {
		got[l.Name] = l.Max
	}

	for name, want := range map[string]string{
		"application-load-balancers": "50", "network-load-balancers": "50", "target-groups": "3000",
		"listeners-per-application-load-balancer": "50", "condition-wildcards-per-alb-rule": "6",
	} {
		if got[name] != want {
			t.Fatalf("limit %s = %q, want %q", name, got[name], want)
		}
	}
}
