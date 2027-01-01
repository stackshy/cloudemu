package aws_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// TestSharedTagsPathRoutedByARN covers the shared /tags/{resourceArn} REST
// path. bedrock-agent claims it only for its own ARNs and registers before
// EKS, whose Matches claims every /tags request. A bedrock-agent ARN must reach
// bedrock-agent and an EKS cluster ARN must still reach EKS.
func TestSharedTagsPathRoutedByARN(t *testing.T) {
	ts := fullAWSServer(t)
	jsonCT := map[string]string{"Content-Type": "application/json"}

	status, resp := doRequest(t, ts, http.MethodPut, "/agents/",
		`{"agentName":"tagged","tags":{"owner":"bedrock"}}`, jsonCT)
	// CreateAgent answers 202 Accepted, as in the service model.
	require.Equalf(t, http.StatusAccepted, status, "CreateAgent body=%s", resp)

	agentARN := jsonField(t, resp, "agent", "agentArn")

	status, resp = doRequest(t, ts, http.MethodGet, "/tags/"+agentARN, "", nil)
	assert.Equalf(t, http.StatusOK, status, "bedrock-agent ListTagsForResource body=%s", resp)
	assert.JSONEqf(t, `{"tags":{"owner":"bedrock"}}`, resp, "bedrock-agent ARN answered by the wrong handler")

	status, resp = doRequest(t, ts, http.MethodPost, "/clusters",
		`{"name":"c1","roleArn":"arn:aws:iam::123456789012:role/eks","tags":{"owner":"eks"}}`, jsonCT)
	require.Equalf(t, http.StatusOK, status, "CreateCluster body=%s", resp)

	clusterARN := jsonField(t, resp, "cluster", "arn")

	status, resp = doRequest(t, ts, http.MethodGet, "/tags/"+clusterARN, "", nil)
	assert.Equalf(t, http.StatusOK, status, "EKS ListTagsForResource body=%s", resp)
	assert.JSONEqf(t, `{"tags":{"owner":"eks"}}`, resp, "EKS ARN answered by the wrong handler")
}

// TestResourceExplorerTagsDoNotShadowOtherServices registers resourceexplorer2
// ahead of EKS on the shared /tags/{arn} path. A view ARN must reach Resource
// Explorer, while EKS and bedrock-agent tag mutations must still reach their
// own handlers.
func TestResourceExplorerTagsDoNotShadowOtherServices(t *testing.T) {
	ts := fullAWSServer(t)
	jsonCT := map[string]string{"Content-Type": "application/json"}

	status, resp := doRequest(t, ts, http.MethodPost, "/CreateView",
		`{"ViewName":"rx-tagged","Tags":{"owner":"rx"}}`, jsonCT)
	require.Equalf(t, http.StatusOK, status, "CreateView body=%s", resp)

	viewARN := jsonField(t, resp, "View", "ViewArn")

	status, resp = doRequest(t, ts, http.MethodGet, "/tags/"+viewARN, "", nil)
	assert.Equalf(t, http.StatusOK, status, "view ListTagsForResource body=%s", resp)
	assert.JSONEqf(t, `{"Tags":{"owner":"rx"}}`, resp, "view ARN answered by the wrong handler")

	status, resp = doRequest(t, ts, http.MethodPost, "/clusters",
		`{"name":"c2","roleArn":"arn:aws:iam::123456789012:role/eks","tags":{"owner":"eks"}}`, jsonCT)
	require.Equalf(t, http.StatusOK, status, "CreateCluster body=%s", resp)

	clusterARN := jsonField(t, resp, "cluster", "arn")

	status, resp = doRequest(t, ts, http.MethodPost, "/tags/"+clusterARN, `{"tags":{"env":"dev"}}`, jsonCT)
	require.Equalf(t, http.StatusOK, status, "EKS TagResource body=%s", resp)

	status, resp = doRequest(t, ts, http.MethodGet, "/tags/"+clusterARN, "", nil)
	assert.Equalf(t, http.StatusOK, status, "EKS ListTagsForResource body=%s", resp)
	assert.JSONEqf(t, `{"tags":{"owner":"eks","env":"dev"}}`, resp, "EKS tag mutation lost")

	status, resp = doRequest(t, ts, http.MethodPut, "/agents/", `{"agentName":"rx-agent"}`, jsonCT)
	require.Equalf(t, http.StatusAccepted, status, "CreateAgent body=%s", resp)

	agentARN := jsonField(t, resp, "agent", "agentArn")

	status, resp = doRequest(t, ts, http.MethodPost, "/tags/"+agentARN, `{"tags":{"team":"a"}}`, jsonCT)
	require.Truef(t, status == http.StatusOK || status == http.StatusNoContent, "bedrock-agent TagResource %d body=%s", status, resp)

	status, resp = doRequest(t, ts, http.MethodGet, "/tags/"+agentARN, "", nil)
	assert.Equalf(t, http.StatusOK, status, "bedrock-agent ListTagsForResource body=%s", resp)
	assert.JSONEqf(t, `{"tags":{"team":"a"}}`, resp, "bedrock-agent tag mutation lost")
}

func jsonField(t *testing.T, body, obj, field string) string {
	t.Helper()

	var out map[string]map[string]any

	require.NoError(t, json.Unmarshal([]byte(body), &out))

	v, _ := out[obj][field].(string)
	require.NotEmptyf(t, v, "%s.%s missing in %s", obj, field, body)

	return v
}

// fullAWSServer builds an httptest server over the complete AWS wire server
// with every handler registered in the real production order.
func fullAWSServer(t *testing.T) *httptest.Server {
	t.Helper()

	srv := awsserver.NewFromProvider(cloudemu.NewAWS())
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	return ts
}

const formContentType = "application/x-www-form-urlencoded"

func doRequest(t *testing.T, ts *httptest.Server, method, path, body string, headers map[string]string) (int, string) {
	t.Helper()

	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}

	req, err := http.NewRequest(method, ts.URL+path, rdr) //nolint:noctx // short-lived test request
	require.NoError(t, err)

	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := ts.Client().Do(req)
	require.NoError(t, err)

	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	return resp.StatusCode, string(raw)
}
