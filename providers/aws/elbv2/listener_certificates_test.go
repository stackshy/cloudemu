package elbv2

import (
	"context"
	"testing"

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

	snap, err := m.Snapshot(ctx, false)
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
