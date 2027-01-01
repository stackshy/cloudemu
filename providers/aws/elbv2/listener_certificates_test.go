package elbv2

import (
	"context"
	"fmt"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

func mkHTTPSListener(t *testing.T, m *Mock) string {
	t.Helper()
	ctx := context.Background()

	lb, err := m.CreateLoadBalancer(ctx, driver.LBConfig{Name: "cert-lb", Type: "application"})
	requireNoError(t, err)

	li, err := m.CreateListener(ctx, driver.ListenerConfig{
		LBARN: lb.ARN, Protocol: "HTTPS", Port: 443,
		Certificates: []driver.Certificate{{CertificateArn: "cert-default", IsDefault: true}},
	})
	requireNoError(t, err)

	return li.ARN
}

func TestListenerCertificatesLifecycle(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	arn := mkHTTPSListener(t, m)

	_, err := m.AddListenerCertificates(ctx, arn, []string{"cert-a", "cert-b", "cert-a"})
	requireNoError(t, err)

	got, err := m.ListListenerCertificates(ctx, arn)
	requireNoError(t, err)

	if len(got) != 3 || !got[0].IsDefault || got[1].CertificateArn != "cert-a" || got[2].CertificateArn != "cert-b" {
		t.Fatalf("list = %+v, want default, cert-a, cert-b", got)
	}

	requireNoError(t, m.RemoveListenerCertificates(ctx, arn, []string{"cert-a", "not-there"}))

	got, err = m.ListListenerCertificates(ctx, arn)
	requireNoError(t, err)

	if len(got) != 2 || got[1].CertificateArn != "cert-b" {
		t.Fatalf("after remove = %+v", got)
	}

	if err = m.RemoveListenerCertificates(ctx, arn, []string{"cert-default"}); err == nil {
		t.Fatal("removing the default certificate must fail")
	}
}

func TestListenerCertificatesSnapshotAndDelete(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	arn := mkHTTPSListener(t, m)

	_, err := m.AddListenerCertificates(ctx, arn, []string{"cert-a"})
	requireNoError(t, err)

	snap, err := snapshottest.Take(ctx, m, snapshot.Options{})
	requireNoError(t, err)

	restored := newTestMock()
	requireNoError(t, restored.Restore(ctx, snap))

	got, err := restored.ListListenerCertificates(ctx, arn)
	requireNoError(t, err)

	if len(got) != 2 || got[1].CertificateArn != "cert-a" {
		t.Fatalf("restored list = %+v", got)
	}

	requireNoError(t, m.DeleteListener(ctx, arn))

	if len(m.listenerCerts) != 0 {
		t.Fatalf("listener delete left certificates behind: %v", m.listenerCerts)
	}
}

func TestListenerCertificatesQuotaIsPerLoadBalancer(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	first := mkHTTPSListener(t, m)

	lbARN := m.listeners.All()[first].LBARN

	second, err := m.CreateListener(ctx, driver.ListenerConfig{
		LBARN: lbARN, Protocol: "HTTPS", Port: 8443,
		Certificates: []driver.Certificate{{CertificateArn: "cert-default-2", IsDefault: true}},
	})
	requireNoError(t, err)

	batch := func(prefix string, n int) []string {
		out := make([]string, 0, n)
		for i := range n {
			out = append(out, fmt.Sprintf("%s-%d", prefix, i))
		}

		return out
	}

	_, err = m.AddListenerCertificates(ctx, first, batch("a", 20))
	requireNoError(t, err)

	_, err = m.AddListenerCertificates(ctx, second.ARN, batch("b", 5))
	requireNoError(t, err)

	if _, err = m.AddListenerCertificates(ctx, second.ARN, []string{"one-too-many"}); err == nil {
		t.Fatal("26th certificate across the load balancer must be rejected")
	}

	// Re-adding an existing entry does not count against the quota.
	if _, err = m.AddListenerCertificates(ctx, second.ARN, []string{"b-0"}); err != nil {
		t.Fatalf("idempotent re-add at the limit: %v", err)
	}
}
