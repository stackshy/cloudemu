package deployments

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"hash/fnv"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	template "github.com/stackshy/cloudemu/v2/internal/armtemplate"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

const (
	uuidBytes       = 16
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

// listCaller builds the template's listKeys()/list*() resolver: a POST of the
// named action on the deployed resource through the ARM router.
func (h *Handler) listCaller(r *http.Request) template.ListCaller {
	return func(id, action, apiVersion string, body map[string]any) (map[string]any, error) {
		var payload []byte

		if body != nil {
			var err error

			payload, err = json.Marshal(body)
			if err != nil {
				return nil, &template.Error{
					Code:    template.CodeInvalidTemplate,
					Message: "the body for '" + action + "' could not be encoded: " + err.Error(),
				}
			}
		}

		rec := h.call(r, http.MethodPost, strings.TrimRight(id, "/")+"/"+action, apiVersion, payload)

		if rec.Code == http.StatusNotFound {
			return nil, &template.Error{
				Code:    template.CodeResourceNotFound,
				Message: "The Resource '" + id + "' was not found.",
			}
		}

		if rec.Code < http.StatusOK || rec.Code >= http.StatusMultipleChoices {
			code, msg := errorOf(rec.Code, rec.Body.Bytes())
			return nil, &template.Error{Code: code, Message: msg}
		}

		v, err := template.DecodeJSON(rec.Body.Bytes())

		res, _ := v.(map[string]any)
		if err != nil || res == nil {
			return nil, &template.Error{
				Code:    template.CodeInvalidTemplate,
				Message: "the action '" + action + "' on '" + id + "' returned an unreadable body",
			}
		}

		return res, nil
	}
}

// apiVersionParam is the query parameter every ARM call carries.
const apiVersionParam = "api-version"

// call sends method to an ARM resource id through the router, keeping the
// caller. The audit stage records each write, as ARM logs every resource a
// deployment touches.
func (h *Handler) call(r *http.Request, method, id, apiVersion string, body []byte) *httptest.ResponseRecorder {
	return h.callQuery(r, method, id, url.Values{apiVersionParam: {apiVersion}}, body)
}

func (h *Handler) callQuery(r *http.Request, method, id string, q url.Values, body []byte) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()

	if h.router == nil {
		azurearm.WriteCErr(rec, cerrors.New(cerrors.Unimplemented, "the deployments handler has no ARM router"))
		return rec
	}

	req := r.Clone(server.WithInnerAudit(r.Context(), true))
	req.Method = method
	req.URL.Path = id
	req.URL.RawPath = ""
	req.URL.RawQuery = q.Encode()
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
	h := fnv.New64a()
	_, _ = h.Write([]byte(strings.ToLower(rt.sub + "/" + rt.rg + "/" + rt.name + "/" + resourceID)))

	return strings.ToUpper(hex.EncodeToString(h.Sum(nil)))
}
