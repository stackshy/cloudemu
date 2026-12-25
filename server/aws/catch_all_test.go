package aws

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	ocmserver "github.com/stackshy/cloudemu/v2/server/openshift/ocm"
)

// unownedService is a SigV4 service no AWS handler serves.
const unownedService = "cloudemunosuch"

// TestGuardNoCatchAllAWS asks every handler of the AWS port, wired like serve
// wires it (OCM and the Kubernetes data plane mounted), whether it claims a
// request signed for a service that does not exist: JSON 1.0 and 1.1 with an
// unknown X-Amz-Target, a query action and REST paths. No handler may claim
// one; the port answers it not-implemented. servetest.CatchAllFile lists
// today's catch-alls. Only this package can list the port's handlers.
func TestGuardNoCatchAllAWS(t *testing.T) {
	p := cloudemu.NewAWS()
	d := DriversFrom(p)
	d.K8sAPI = kubernetes.NewAPIServer()
	d.OCM = ocmserver.New(p.OCM)

	hs, _ := handlers(d)

	signed := func(method, target, contentType, body string, header ...string) func() *http.Request {
		return func() *http.Request {
			r := httptest.NewRequest(method, target, strings.NewReader(body))
			r.Header.Set("Authorization", servetest.SigV4Authorization(unownedService))
			r.Header.Set("X-Amz-Date", "20260101T000000Z")

			if contentType != "" {
				r.Header.Set("Content-Type", contentType)
			}

			for i := 0; i+1 < len(header); i += 2 {
				r.Header.Set(header[i], header[i+1])
			}

			return r
		}
	}

	servetest.CheckNoCatchAll(t, "aws", hs, map[string]func() *http.Request{
		"json10-target": signed(http.MethodPost, "/", "application/x-amz-json-1.0", "{}",
			"X-Amz-Target", "CloudEmuNoSuchService_20991231.DescribeNothing"),
		"json11-target": signed(http.MethodPost, "/", "application/x-amz-json-1.1", "{}",
			"X-Amz-Target", "CloudEmuNoSuchService.DescribeNothing"),
		"query-action": signed(http.MethodPost, "/", "application/x-www-form-urlencoded",
			"Action=DescribeNothing&Version=2099-12-31"),
		"rest-get":  signed(http.MethodGet, "/2099-12-31/cloudemu-no-such-things/x", "", ""),
		"rest-post": signed(http.MethodPost, "/2099-12-31/cloudemu-no-such-things", "application/json", "{}"),
	})
}
