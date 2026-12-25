package serverkit

import (
	"encoding/json"
	"flag"
	"fmt"
	"mime"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/server"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	k8sserver "github.com/stackshy/cloudemu/v2/server/kubernetes"
)

var updateRoutingGolden = flag.Bool("update", false, "rewrite testdata/routing_golden.txt rows without an expected-after value")

// TestRoutingGolden pins which handler answers each request on the AWS port,
// built the way serve builds it (OCM and the Kubernetes data plane mounted),
// and what the Kubernetes listener answers. The [aws] rows record the handler
// type the dispatcher picks; the region mux in front only picks which
// region's copy of that dispatcher runs. The Kubernetes listener has no
// dispatcher, so its [k8s] rows record what it answers: status and kind, or
// the document type. {api} in an [aws] host is an HTTP API that exists and
// {uid} in a [k8s] target a registered cluster. server/aws checks that a row
// reaches every handler of the AWS port (TestRoutingGoldenReachesEveryHandler).
func TestRoutingGolden(t *testing.T) {
	k8s := kubernetes.NewAPIServer()
	uid, _ := k8s.RegisterCluster()

	b := newAWSBuild(k8s, nil, func() *awsserver.RegionMux { return nil })

	awsPort, ok := b.server(b.base).(*server.Server)
	if !ok {
		t.Fatalf("the AWS port's region server is %T, not *server.Server", b.server(b.base))
	}

	apiID := seedHTTPAPI(t, awsPort)

	servetest.CheckRoutingGolden(t, "testdata/routing_golden.txt", *updateRoutingGolden, func(row servetest.RoutingRow) string {
		switch row.Section {
		case "aws":
			row.Host = strings.ReplaceAll(row.Host, "{api}", apiID)

			return fmt.Sprintf("%T", awsPort.Match(row.Request()))
		case "k8s":
			row.Target = strings.ReplaceAll(row.Target, "{uid}", uid)

			return k8sAnswer(k8s, row.Request())
		}

		t.Fatalf("%s: unknown section %q", row.Name(), row.Section)

		return ""
	})
}

// seedHTTPAPI creates an API Gateway v2 HTTP API on the AWS port and returns
// its id: the v2 data plane claims only requests to an API that exists.
func seedHTTPAPI(t *testing.T, awsPort http.Handler) string {
	t.Helper()

	req := httptest.NewRequest(http.MethodPost, "/v2/apis", strings.NewReader(`{"name":"golden","protocolType":"HTTP"}`))
	req.Header.Set("Content-Type", "application/json")

	rec := httptest.NewRecorder()
	awsPort.ServeHTTP(rec, req)

	var api struct {
		APIID string `json:"apiId"`
	}

	if err := json.Unmarshal(rec.Body.Bytes(), &api); err != nil || api.APIID == "" {
		t.Fatalf("create HTTP API: %d %s", rec.Code, rec.Body.String())
	}

	return api.APIID
}

// k8sAnswer serves r on the Kubernetes listener and names the answer:
// kubernetes:<status>:<kind>, where kind is the object kind, the OpenAPI
// document type or the media type.
func k8sAnswer(k8s *kubernetes.APIServer, r *http.Request) string {
	rec := httptest.NewRecorder()
	k8sserver.New(k8s).ServeHTTP(rec, r)

	what, _, _ := mime.ParseMediaType(rec.Header().Get("Content-Type"))

	var doc map[string]any
	if json.Unmarshal(rec.Body.Bytes(), &doc) == nil {
		switch {
		case doc["kind"] != nil:
			what = fmt.Sprint(doc["kind"])
		case doc["openapi"] != nil:
			what = "openapi-" + fmt.Sprint(doc["openapi"])
		case doc["swagger"] != nil:
			what = "swagger-" + fmt.Sprint(doc["swagger"])
		case doc["paths"] != nil:
			what = "openapi-v3-discovery"
		}
	}

	return "kubernetes:" + strconv.Itoa(rec.Code) + ":" + what
}

// TestDeclaredRoutesMatchGolden resolves the [k8s] golden rows with a router
// built from the routes the Kubernetes listener declares: every row must
// reach its handler. server/aws resolves the [aws] rows the same way, since
// only that package can list the AWS port's handlers.
func TestDeclaredRoutesMatchGolden(t *testing.T) {
	k8s := kubernetes.NewAPIServer()
	uid, _ := k8s.RegisterCluster()

	listener := k8sserver.NewListener(k8s)

	k8sRouter, err := server.NewRouter([]server.Handler{listener})
	if err != nil {
		t.Fatal(err)
	}

	rows, err := servetest.ReadRoutingGolden("testdata/routing_golden.txt")
	if err != nil {
		t.Fatal(err)
	}

	for i := range rows {
		row := rows[i]
		if row.Section != "k8s" {
			continue
		}

		row.Target = strings.ReplaceAll(row.Target, "{uid}", uid)

		if _, _, h := k8sRouter.Resolve(row.Request()); h != listener {
			t.Errorf("%s: declared winner %T, want the Kubernetes listener", row.Name(), h)
		}
	}
}
