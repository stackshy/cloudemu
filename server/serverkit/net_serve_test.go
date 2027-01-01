package serverkit

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/topology"
	"github.com/stackshy/cloudemu/v2/providers/aws/ec2"
	"github.com/stackshy/cloudemu/v2/providers/aws/route53"
	"github.com/stackshy/cloudemu/v2/providers/aws/vpc"
)

func emptyNetBackends() []*Backend {
	o := config.NewOptions()

	return []*Backend{{Name: providerAWS, Topology: topology.New(ec2.New(o), vpc.New(o), route53.New(o))}}
}

func TestNetPort(t *testing.T) {
	if p, err := netPort(""); err != nil || p != 0 {
		t.Fatalf("netPort(empty) = %d, %v", p, err)
	}
	if p, err := netPort("5432"); err != nil || p != 5432 {
		t.Fatalf("netPort(5432) = %d, %v", p, err)
	}
	if _, err := netPort("nope"); err == nil {
		t.Fatal("netPort(nope) = nil error, want error")
	}
}

func TestServeCanConnectValidation(t *testing.T) {
	aws := emptyNetBackends()

	// Missing from/to → 400.
	rec := httptest.NewRecorder()
	serveCanConnect(rec, httptest.NewRequest(http.MethodGet, "/_cloudemu/net/can-connect", nil), aws)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing params = %d, want 400", rec.Code)
	}

	// Invalid port → 400.
	rec = httptest.NewRecorder()
	serveCanConnect(rec, httptest.NewRequest(http.MethodGet, "/_cloudemu/net/can-connect?from=i-a&to=i-b&port=x", nil), aws)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad port = %d, want 400", rec.Code)
	}

	// Unknown instance → 404 naming it.
	rec = httptest.NewRecorder()
	serveCanConnect(rec, httptest.NewRequest(http.MethodGet, "/_cloudemu/net/can-connect?from=i-a&to=i-b&port=80", nil), aws)
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "instance i-a not found") {
		t.Fatalf("unknown instance = %d %q, want 404 naming i-a", rec.Code, rec.Body.String())
	}
}

func TestServeTraceValidation(t *testing.T) {
	aws := emptyNetBackends()

	// Missing destination IP → 400.
	rec := httptest.NewRecorder()
	serveTrace(rec, httptest.NewRequest(http.MethodGet, "/_cloudemu/net/trace?from=i-a", nil), aws)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing dest = %d, want 400", rec.Code)
	}

	// Unknown instance → 404.
	rec = httptest.NewRecorder()
	serveTrace(rec, httptest.NewRequest(http.MethodGet, "/_cloudemu/net/trace?from=i-a&to=10.0.0.5", nil), aws)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown instance trace = %d, want 404", rec.Code)
	}
}
