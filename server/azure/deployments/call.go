package deployments

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/azure/deployments/template"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

const (
	uuidBytes       = 16
	opIDBytes       = 8
	groupAPIVersion = "2021-04-01"
)

// reader builds the template's reference() resolver: a GET of the deployed
// resource through the ARM router.
func (h *Handler) reader(r *http.Request) template.ReferenceReader {
	return func(id, apiVersion string) (map[string]any, error) {
		rec := h.call(r, http.MethodGet, id, apiVersion, nil)

		if rec.Code == http.StatusNotFound {
			return nil, &template.Error{
				Code:    template.CodeResourceNotFound,
				Message: "The Resource '" + id + "' was not found.",
			}
		}

		if rec.Code != http.StatusOK {
			code, msg := errorOf(rec.Code, rec.Body.Bytes())
			return nil, &template.Error{Code: code, Message: msg}
		}

		v, err := template.DecodeJSON(rec.Body.Bytes())

		body, _ := v.(map[string]any)
		if err != nil || body == nil {
			return nil, &template.Error{Code: template.CodeInvalidTemplate, Message: "the resource '" + id + "' returned an unreadable body"}
		}

		return body, nil
	}
}

// call sends method to an ARM resource id through the router, keeping the
// caller's host and credentials.
func (h *Handler) call(r *http.Request, method, id, apiVersion string, body []byte) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()

	if h.router == nil {
		azurearm.WriteError(rec, http.StatusNotImplemented, codeNotImplemented, "the deployments handler has no ARM router")
		return rec
	}

	req := r.Clone(r.Context())
	req.Method = method
	req.URL.Path = id
	req.URL.RawPath = ""
	req.URL.RawQuery = url.Values{"api-version": {apiVersion}}.Encode()
	req.RequestURI = ""
	req.Body = http.NoBody
	req.ContentLength = int64(len(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Del("If-Match")
	req.Header.Del("If-None-Match")

	if body != nil {
		req.Body = io.NopCloser(bytes.NewReader(body))
	}

	h.router.ServeHTTP(rec, req)

	return rec
}

// groupInfo is what a deployment needs from its resource group.
type groupInfo struct {
	Name     string            `json:"name"`
	Location string            `json:"location"`
	Tags     map[string]string `json:"tags"`
}

func (g *groupInfo) name(rt *route) string {
	if g.Name != "" {
		return g.Name
	}

	return rt.rg
}

func (h *Handler) resourceGroupInfo(r *http.Request, rt *route) *groupInfo {
	info := &groupInfo{}

	rec := h.call(r, http.MethodGet, "/subscriptions/"+rt.sub+"/resourcegroups/"+rt.rg, groupAPIVersion, nil)
	if rec.Code == http.StatusOK {
		_ = json.Unmarshal(rec.Body.Bytes(), info)
	}

	return info
}

func marshalParams(raw map[string]json.RawMessage) json.RawMessage {
	if raw == nil {
		return nil
	}

	b, err := json.Marshal(raw)
	if err != nil {
		return nil
	}

	return b
}

func newGUID() string {
	b := make([]byte, uuidBytes)
	_, _ = rand.Read(b)

	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80

	h := hex.EncodeToString(b)

	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

// operationID derives the id of a deployment operation from the deployment and
// the resource, shaped like the 16 character ids ARM issues.
func operationID(rt *route, resourceID string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(rt.sub + "/" + rt.rg + "/" + rt.name + "/" + resourceID)))
	return strings.ToUpper(hex.EncodeToString(sum[:opIDBytes]))
}

// absoluteURL returns scheme://host for the request.
func absoluteURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}

	return scheme + "://" + r.Host
}

// statusURL is the poll URL for operation opID on a deployment.
func statusURL(r *http.Request, rt *route, opID string) string {
	return absoluteURL(r) + "/subscriptions/" + rt.sub + "/resourcegroups/" + rt.rg +
		"/providers/Microsoft.Resources/deployments/" + rt.name + "/operationStatuses/" + opID +
		"?api-version=" + apiVersion(r)
}

func apiVersion(r *http.Request) string {
	if v := r.URL.Query().Get("api-version"); v != "" {
		return v
	}

	return groupAPIVersion
}
