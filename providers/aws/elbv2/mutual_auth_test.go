package elbv2

import (
	"context"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

func mustListener(t *testing.T, m *Mock, lbARN string, ma *driver.MutualAuth) *driver.ListenerInfo {
	t.Helper()

	li, err := m.CreateListener(context.Background(), driver.ListenerConfig{
		LBARN: lbARN, Protocol: "HTTPS", Port: 443, Certificates: testCerts, MutualAuth: ma,
	})
	requireNoError(t, err)

	return li
}

func TestListenerMutualAuthentication(t *testing.T) {
	ctx := context.Background()
	m, _, _ := newTrustMock(t)

	ts, err := m.CreateTrustStore(ctx, "mtls", bundleSrc, nil)
	requireNoError(t, err)

	lb := createTestLB(m)

	create := func(proto string, ma *driver.MutualAuth) error {
		cfg := driver.ListenerConfig{LBARN: lb.ARN, Protocol: proto, Port: 443, MutualAuth: ma}
		if proto == "HTTPS" {
			cfg.Certificates = testCerts
		} else {
			cfg.DefaultActions = []driver.RuleAction{{Type: "fixed-response"}}
		}

		_, err := m.CreateListener(ctx, cfg)

		return err
	}

	tests := []struct {
		name  string
		proto string
		ma    *driver.MutualAuth
		code  string // "" success; "invalid" InvalidArgument
	}{
		{"off", "HTTPS", &driver.MutualAuth{Mode: "off"}, ""},
		{"default mode is off", "HTTPS", &driver.MutualAuth{}, ""},
		{"passthrough", "HTTPS", &driver.MutualAuth{Mode: "passthrough"}, ""},
		{"passthrough with store", "HTTPS", &driver.MutualAuth{Mode: "passthrough", TrustStoreARN: ts.ARN}, "invalid"},
		{"verify", "HTTPS", &driver.MutualAuth{Mode: "verify", TrustStoreARN: ts.ARN}, ""},
		{"verify without store", "HTTPS", &driver.MutualAuth{Mode: "verify"}, "invalid"},
		{"verify unknown store", "HTTPS", &driver.MutualAuth{Mode: "verify", TrustStoreARN: ts.ARN + "x"}, driver.ELBReasonTrustStoreNotFound},
		{"bad mode", "HTTPS", &driver.MutualAuth{Mode: "strict"}, "invalid"},
		{"http listener verify", "HTTP", &driver.MutualAuth{Mode: "verify", TrustStoreARN: ts.ARN}, "invalid"},
		{"http listener off", "HTTP", &driver.MutualAuth{Mode: "off"}, ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := create(tc.proto, tc.ma)

			switch tc.code {
			case "":
				requireNoError(t, err)
			case "invalid":
				if !errors.IsInvalidArgument(err) {
					t.Fatalf("err = %v, want InvalidArgument", err)
				}
			default:
				if cerrors.ReasonOf(err) != tc.code {
					t.Fatalf("err = %v, want %s", err, tc.code)
				}
			}
		})
	}
}

func TestListenerMutualAuthEchoAndModify(t *testing.T) {
	ctx := context.Background()
	m, _, _ := newTrustMock(t)

	ts, err := m.CreateTrustStore(ctx, "mtls", bundleSrc, nil)
	requireNoError(t, err)

	lb := createTestLB(m)
	li := mustListener(t, m, lb.ARN, &driver.MutualAuth{Mode: "verify", TrustStoreARN: ts.ARN, AdvertiseCANames: "on"})

	if li.MutualAuth == nil || li.MutualAuth.Mode != "verify" || li.MutualAuth.AssociationStatus != "active" ||
		li.MutualAuth.AdvertiseCANames != "on" {
		t.Fatalf("created mutual auth = %+v", li.MutualAuth)
	}

	// A modify that does not mention mutual auth keeps it.
	requireNoError(t, m.ModifyListener(ctx, driver.ModifyListenerInput{ListenerARN: li.ARN, Port: 8443}))

	got, _ := m.GetListener(ctx, li.ARN)
	if got.MutualAuth == nil || got.MutualAuth.TrustStoreARN != ts.ARN || got.Port != 8443 {
		t.Fatalf("after unrelated modify = %+v", got)
	}

	if err = m.DeleteTrustStore(ctx, ts.ARN); cerrors.ReasonOf(err) != driver.ELBReasonTrustStoreInUse {
		t.Fatalf("delete while in use: %v", err)
	}

	// Mode off clears the store, which can then be deleted.
	requireNoError(t, m.ModifyListener(ctx, driver.ModifyListenerInput{
		ListenerARN: li.ARN, MutualAuth: &driver.MutualAuth{Mode: "off", TrustStoreARN: ts.ARN},
	}))

	got, _ = m.GetListener(ctx, li.ARN)
	if got.MutualAuth.Mode != "off" || got.MutualAuth.TrustStoreARN != "" {
		t.Fatalf("after off = %+v", got.MutualAuth)
	}

	requireNoError(t, m.DeleteTrustStore(ctx, ts.ARN))
}

func TestListenerMutualAuthVerifyQuota(t *testing.T) {
	ctx := context.Background()
	m, _, _ := newTrustMock(t)

	ts, err := m.CreateTrustStore(ctx, "mtls", bundleSrc, nil)
	requireNoError(t, err)

	lb := createTestLB(m)

	for i := 0; i < maxVerifyListeners; i++ {
		_, err = m.CreateListener(ctx, driver.ListenerConfig{
			LBARN: lb.ARN, Protocol: "HTTPS", Port: 443 + i, Certificates: testCerts,
			MutualAuth: &driver.MutualAuth{Mode: "verify", TrustStoreARN: ts.ARN},
		})
		requireNoError(t, err)
	}

	_, err = m.CreateListener(ctx, driver.ListenerConfig{
		LBARN: lb.ARN, Protocol: "HTTPS", Port: 9443, Certificates: testCerts,
		MutualAuth: &driver.MutualAuth{Mode: "verify", TrustStoreARN: ts.ARN},
	})
	if cerrors.ReasonOf(err) != driver.ELBReasonInvalidConfigurationRequest {
		t.Fatalf("third verify listener err = %v", err)
	}
}

func TestListenerMutualAuthTrustStoreNotReady(t *testing.T) {
	ctx := context.Background()
	m, _, _ := newTrustMock(t)

	m.trustSettle.Begin("x", "CREATING", m.opts.Clock.Now(), 0) // no-op, zero window

	ts, err := m.CreateTrustStore(ctx, "mtls", bundleSrc, nil)
	requireNoError(t, err)

	m.trustSettle.Begin(ts.ARN, driver.TrustStoreCreating, m.opts.Clock.Now(), 1<<40)

	lb := createTestLB(m)

	_, err = m.CreateListener(ctx, driver.ListenerConfig{
		LBARN: lb.ARN, Protocol: "HTTPS", Port: 443, Certificates: testCerts,
		MutualAuth: &driver.MutualAuth{Mode: "verify", TrustStoreARN: ts.ARN},
	})
	if cerrors.ReasonOf(err) != driver.ELBReasonTrustStoreNotReady {
		t.Fatalf("err = %v, want TrustStoreNotReady", err)
	}
}

func TestListenerMutualAuthAdvertiseCANamesValidation(t *testing.T) {
	ctx := context.Background()
	m, _, _ := newTrustMock(t)

	ts, err := m.CreateTrustStore(ctx, "adv", bundleSrc, nil)
	requireNoError(t, err)

	lb := createTestLB(m)

	_, err = m.CreateListener(ctx, driver.ListenerConfig{
		LBARN: lb.ARN, Protocol: "HTTPS", Port: 443, Certificates: testCerts,
		MutualAuth: &driver.MutualAuth{Mode: "verify", TrustStoreARN: ts.ARN, AdvertiseCANames: "yes"},
	})
	if !errors.IsInvalidArgument(err) {
		t.Fatalf("create err = %v, want InvalidArgument", err)
	}

	li := mustListener(t, m, lb.ARN, &driver.MutualAuth{Mode: "verify", TrustStoreARN: ts.ARN, AdvertiseCANames: "off"})

	err = m.ModifyListener(ctx, driver.ModifyListenerInput{
		ListenerARN: li.ARN, MutualAuth: &driver.MutualAuth{Mode: "verify", TrustStoreARN: ts.ARN, AdvertiseCANames: "ON"},
	})
	if !errors.IsInvalidArgument(err) {
		t.Fatalf("modify err = %v, want InvalidArgument", err)
	}
}

// A port-only ModifyListener racing a Mode=off modify and DeleteTrustStore must
// never leave the listener pointing at a deleted trust store.
func TestModifyListenerPortOnlyVersusTrustStoreDelete(t *testing.T) {
	ctx := context.Background()

	for i := 0; i < 2000; i++ {
		m, _, _ := newTrustMock(t)

		ts, err := m.CreateTrustStore(ctx, "race", bundleSrc, nil)
		requireNoError(t, err)

		lb := createTestLB(m)
		li := mustListener(t, m, lb.ARN, &driver.MutualAuth{Mode: "verify", TrustStoreARN: ts.ARN})

		var wg sync.WaitGroup

		wg.Add(2)

		go func() {
			defer wg.Done()

			_ = m.ModifyListener(ctx, driver.ModifyListenerInput{ListenerARN: li.ARN, Port: 8443})
		}()

		go func() {
			defer wg.Done()

			_ = m.ModifyListener(ctx, driver.ModifyListenerInput{ListenerARN: li.ARN, MutualAuth: &driver.MutualAuth{Mode: "off"}})
			_ = m.DeleteTrustStore(ctx, ts.ARN)
		}()

		wg.Wait()

		got, _ := m.GetListener(ctx, li.ARN)
		_, stillThere := m.trustStores[ts.ARN]

		if got.MutualAuth != nil && got.MutualAuth.TrustStoreARN == ts.ARN && !stillThere {
			t.Fatalf("iteration %d: listener points at deleted trust store", i)
		}
	}
}

// Network Load Balancers take off and verify on TLS listeners only
// (MutualAuthenticationAttributes; CreateListener "[HTTPS and TLS listeners]").
func TestListenerMutualAuthNetworkLoadBalancer(t *testing.T) {
	ctx := context.Background()
	m, _, _ := newTrustMock(t)

	ts, err := m.CreateTrustStore(ctx, "nlb", bundleSrc, nil)
	requireNoError(t, err)

	nlb, err := m.CreateLoadBalancer(ctx, driver.LBConfig{Name: "nlb", Type: "network", Subnets: []string{"subnet-1"}})
	requireNoError(t, err)

	alb := createTestLB(m)

	create := func(lbARN, proto string, port int, ma *driver.MutualAuth) (*driver.ListenerInfo, error) {
		cfg := driver.ListenerConfig{LBARN: lbARN, Protocol: proto, Port: port, MutualAuth: ma}
		if proto == "HTTPS" || proto == "TLS" {
			cfg.Certificates = testCerts
		}

		if proto != "HTTPS" {
			cfg.DefaultActions = []driver.RuleAction{{Type: "fixed-response"}}
		}

		return m.CreateListener(ctx, cfg)
	}

	verify := &driver.MutualAuth{Mode: "verify", TrustStoreARN: ts.ARN}

	li, err := create(nlb.ARN, "TLS", 443, verify)
	requireNoError(t, err)

	if li.MutualAuth.Mode != "verify" || li.MutualAuth.TrustStoreARN != ts.ARN {
		t.Fatalf("nlb tls mutual auth = %+v", li.MutualAuth)
	}

	invalid := []struct {
		name  string
		lb    string
		proto string
		ma    *driver.MutualAuth
	}{
		{"nlb passthrough", nlb.ARN, "TLS", &driver.MutualAuth{Mode: "passthrough"}},
		{"nlb tcp verify", nlb.ARN, "TCP", verify},
		{"nlb udp verify", nlb.ARN, "UDP", verify},
		{"alb http verify", alb.ARN, "HTTP", verify},
	}

	for i, tc := range invalid {
		if _, err = create(tc.lb, tc.proto, 1000+i, tc.ma); !errors.IsInvalidArgument(err) {
			t.Errorf("%s: err = %v, want InvalidArgument", tc.name, err)
		}
	}

	if _, err = create(nlb.ARN, "TCP", 2000, &driver.MutualAuth{Mode: "off"}); err != nil {
		t.Fatalf("nlb tcp off: %v", err)
	}

	// Switching the verify listener to TCP without touching mutual auth fails.
	err = m.ModifyListener(ctx, driver.ModifyListenerInput{ListenerARN: li.ARN, Protocol: "TCP"})
	if !errors.IsInvalidArgument(err) {
		t.Fatalf("modify to tcp: %v", err)
	}

	if err = m.DeleteTrustStore(ctx, ts.ARN); cerrors.ReasonOf(err) != driver.ELBReasonTrustStoreInUse {
		t.Fatalf("delete in use by nlb listener: %v", err)
	}
}

// Read paths return copies, so a caller editing the result cannot clear the
// stored trust store and slip past TrustStoreInUse.
func TestListenerReadsCopyMutualAuth(t *testing.T) {
	ctx := context.Background()
	m, _, _ := newTrustMock(t)

	ts, err := m.CreateTrustStore(ctx, "copy", bundleSrc, nil)
	requireNoError(t, err)

	lb := createTestLB(m)
	li := mustListener(t, m, lb.ARN, &driver.MutualAuth{Mode: "verify", TrustStoreARN: ts.ARN})

	listed, err := m.DescribeListeners(ctx, lb.ARN)
	requireNoError(t, err)
	listed[0].MutualAuth.TrustStoreARN = ""

	got, err := m.GetListener(ctx, li.ARN)
	requireNoError(t, err)
	got.MutualAuth.TrustStoreARN = ""

	if err = m.DeleteTrustStore(ctx, ts.ARN); cerrors.ReasonOf(err) != driver.ELBReasonTrustStoreInUse {
		t.Fatalf("delete after editing returned copies: %v", err)
	}
}
