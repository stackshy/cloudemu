package apigatewayv2

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
)

const (
	segVpcLinks    = "vpclinks"
	segDomains     = "domainnames"
	segAPIMappings = "apimappings"
	segRouteResps  = "routeresponses"
	segIntResps    = "integrationresponses"
	segTemplate    = "template"
	segRoutes      = "routes"
	segIntegration = "integrations"
	trueString     = "true"
	falseString    = "false"
)

// needExt answers 501 when the backend lacks the extended API.
func (h *Handler) needExt(w http.ResponseWriter) bool {
	if h.ex == nil {
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, awsjson.ReasonNotSupported, "operation not supported by this backend"))
		return false
	}

	return true
}

// serveAccount routes the account-level /v2/vpclinks and /v2/domainnames trees.
func (h *Handler) serveAccount(w http.ResponseWriter, r *http.Request) {
	if !h.needExt(w) {
		return
	}

	segs := strings.Split(strings.Trim(r.URL.Path, "/"), "/")[1:]
	if segs[0] == segVpcLinks {
		h.serveVpcLinkTree(w, r, segs[1:])
		return
	}

	h.serveDomainTree(w, r, segs[1:])
}

// serveVpcLinkTree routes the segments after /v2/vpclinks.
func (h *Handler) serveVpcLinkTree(w http.ResponseWriter, r *http.Request, rest []string) {
	switch len(rest) {
	case 0:
		h.serveVpcLinks(w, r)
	case 1:
		h.serveVpcLinkItem(w, r, rest[0])
	default:
		writeErr(w, cerrors.New(cerrors.NotFound, "unsupported apigatewayv2 path"))
	}
}

// serveDomainTree routes the segments after /v2/domainnames.
func (h *Handler) serveDomainTree(w http.ResponseWriter, r *http.Request, rest []string) {
	switch {
	case len(rest) == 0:
		h.serveDomains(w, r)
	case len(rest) == 1:
		h.serveDomainItem(w, r, rest[0])
	case len(rest) == 2 && rest[1] == segAPIMappings:
		h.serveMappings(w, r, rest[0])
	case len(rest) == 3 && rest[1] == segAPIMappings:
		h.serveMappingItem(w, r, rest[0], rest[2])
	default:
		writeErr(w, cerrors.New(cerrors.NotFound, "unsupported apigatewayv2 path"))
	}
}

func (h *Handler) serveVpcLinks(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		serveList(w, func() ([]driver.VpcLink, string, error) { return h.ex.GetVpcLinks(r.Context(), pageInput(r)) }, toVpcLinkResponse)
	case http.MethodPost:
		var req vpcLinkRequest
		if !decodeJSON(w, r, &req) {
			return
		}

		l, err := h.ex.CreateVpcLink(r.Context(), &driver.CreateVpcLinkInput{
			Name: req.Name, SecurityGroupIDs: req.SecurityGroupIDs, SubnetIDs: req.SubnetIDs, Tags: req.Tags,
		})
		if err != nil {
			writeErr(w, err)
			return
		}

		writeJSON(w, http.StatusCreated, toVpcLinkResponse(l))
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) serveVpcLinkItem(w http.ResponseWriter, r *http.Request, id string) {
	switch r.Method {
	case http.MethodGet:
		l, err := h.ex.GetVpcLink(r.Context(), id)
		if err != nil {
			writeErr(w, err)
			return
		}

		writeJSON(w, http.StatusOK, toVpcLinkResponse(l))
	case http.MethodPatch:
		var req struct {
			Name *string `json:"name"`
		}

		if !decodeJSON(w, r, &req) {
			return
		}

		l, err := h.ex.UpdateVpcLink(r.Context(), id, &driver.UpdateVpcLinkInput{Name: req.Name})
		if err != nil {
			writeErr(w, err)
			return
		}

		writeJSON(w, http.StatusOK, toVpcLinkResponse(l))
	case http.MethodDelete:
		if err := h.ex.DeleteVpcLink(r.Context(), id); err != nil {
			writeErr(w, err)
			return
		}

		w.WriteHeader(http.StatusAccepted)
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) serveDomains(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		serveList(w, func() ([]driver.DomainName, string, error) { return h.ex.GetDomainNames(r.Context(), pageInput(r)) }, toDomainResponse)
	case http.MethodPost:
		var req domainRequest
		if !decodeJSON(w, r, &req) {
			return
		}

		d, err := h.ex.CreateDomainName(r.Context(), &driver.CreateDomainNameInput{
			DomainName: req.DomainName, Configurations: domainConfigsToDriver(req.Configurations),
			MutualTLS: mutualTLSToDriver(req.MutualTLS), RoutingMode: req.RoutingMode, Tags: req.Tags,
		})
		if err != nil {
			writeErr(w, err)
			return
		}

		writeJSON(w, http.StatusCreated, toDomainResponse(d))
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) serveDomainItem(w http.ResponseWriter, r *http.Request, name string) {
	serveItem(w, r,
		func() (*driver.DomainName, error) { return h.ex.GetDomainName(r.Context(), name) },
		toDomainResponse,
		func() {
			var req updateDomainRequest
			if !decodeJSON(w, r, &req) {
				return
			}

			d, err := h.ex.UpdateDomainName(r.Context(), name, &driver.UpdateDomainNameInput{
				Configurations: domainConfigsToDriver(req.Configurations), MutualTLS: mutualTLSToDriver(req.MutualTLS),
				RoutingMode: req.RoutingMode,
			})
			if err != nil {
				writeErr(w, err)
				return
			}

			writeJSON(w, http.StatusOK, toDomainResponse(d))
		},
		func() error { return h.ex.DeleteDomainName(r.Context(), name) },
	)
}

func (h *Handler) serveMappings(w http.ResponseWriter, r *http.Request, domain string) {
	switch r.Method {
	case http.MethodGet:
		serveList(w, func() ([]driver.APIMapping, string, error) {
			return h.ex.GetAPIMappings(r.Context(), domain, pageInput(r))
		}, toMappingResponse)
	case http.MethodPost:
		var req mappingRequest
		if !decodeJSON(w, r, &req) {
			return
		}

		mp, err := h.ex.CreateAPIMapping(r.Context(), domain, &driver.CreateAPIMappingInput{
			APIID: deref(req.APIID), Stage: deref(req.Stage), APIMappingKey: deref(req.APIMappingKey),
		})
		if err != nil {
			writeErr(w, err)
			return
		}

		writeJSON(w, http.StatusCreated, toMappingResponse(mp))
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) serveMappingItem(w http.ResponseWriter, r *http.Request, domain, id string) {
	serveItem(w, r,
		func() (*driver.APIMapping, error) { return h.ex.GetAPIMapping(r.Context(), domain, id) },
		toMappingResponse,
		func() {
			var req mappingRequest
			if !decodeJSON(w, r, &req) {
				return
			}

			mp, err := h.ex.UpdateAPIMapping(r.Context(), domain, id, &driver.UpdateAPIMappingInput{
				APIID: req.APIID, Stage: req.Stage, APIMappingKey: req.APIMappingKey,
			})
			if err != nil {
				writeErr(w, err)
				return
			}

			writeJSON(w, http.StatusOK, toMappingResponse(mp))
		},
		func() error { return h.ex.DeleteAPIMapping(r.Context(), domain, id) },
	)
}

// serveNested routes {apiId}/{routes|integrations|models}/{id}/{child}.
func (h *Handler) serveNested(w http.ResponseWriter, r *http.Request, segs []string) {
	if !h.needExt(w) {
		return
	}

	apiID, parent, id, child := segs[0], segs[1], segs[2], segs[3]

	switch {
	case parent == segRoutes && child == segRouteResps:
		h.serveRouteResponses(w, r, apiID, id)
	case parent == segIntegration && child == segIntResps:
		h.serveIntegrationResponses(w, r, apiID, id)
	case parent == subModels && child == segTemplate && r.Method == http.MethodGet:
		t, err := h.ex.GetModelTemplate(r.Context(), apiID, id)
		if err != nil {
			writeErr(w, err)
			return
		}

		writeJSON(w, http.StatusOK, map[string]string{"value": t})
	default:
		writeErr(w, cerrors.New(cerrors.NotFound, "unsupported apigatewayv2 path"))
	}
}

// serveNestedItem routes {apiId}/{routes|integrations}/{id}/{child}/{childId}.
func (h *Handler) serveNestedItem(w http.ResponseWriter, r *http.Request, segs []string) {
	if !h.needExt(w) {
		return
	}

	apiID, parent, id, child, childID := segs[0], segs[1], segs[2], segs[3], segs[4]

	switch {
	case parent == segRoutes && child == segRouteResps:
		h.serveRouteResponseItem(w, r, apiID, id, childID)
	case parent == segIntegration && child == segIntResps:
		h.serveIntegrationResponseItem(w, r, apiID, id, childID)
	default:
		writeErr(w, cerrors.New(cerrors.NotFound, "unsupported apigatewayv2 path"))
	}
}

func (h *Handler) serveRouteResponses(w http.ResponseWriter, r *http.Request, apiID, routeID string) {
	switch r.Method {
	case http.MethodGet:
		serveList(w, func() ([]driver.RouteResponse, string, error) {
			return h.ex.GetRouteResponses(r.Context(), apiID, routeID, pageInput(r))
		}, toRouteResponseWire)
	case http.MethodPost:
		var req routeResponseRequest
		if !decodeJSON(w, r, &req) {
			return
		}

		rr, err := h.ex.CreateRouteResponse(r.Context(), apiID, routeID, &driver.CreateRouteResponseInput{
			RouteResponseKey: deref(req.RouteResponseKey), ModelSelectionExpression: deref(req.ModelSelectionExpression),
			ResponseModels: req.ResponseModels, ResponseParameters: paramsToDriver(req.ResponseParameters),
		})
		if err != nil {
			writeErr(w, err)
			return
		}

		writeJSON(w, http.StatusCreated, toRouteResponseWire(rr))
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) serveRouteResponseItem(w http.ResponseWriter, r *http.Request, apiID, routeID, id string) {
	serveItem(w, r,
		func() (*driver.RouteResponse, error) { return h.ex.GetRouteResponse(r.Context(), apiID, routeID, id) },
		toRouteResponseWire,
		func() {
			var req routeResponseRequest
			if !decodeJSON(w, r, &req) {
				return
			}

			rr, err := h.ex.UpdateRouteResponse(r.Context(), apiID, routeID, id, &driver.UpdateRouteResponseInput{
				RouteResponseKey: req.RouteResponseKey, ModelSelectionExpression: req.ModelSelectionExpression,
				ResponseModels: req.ResponseModels, ResponseParameters: paramsToDriver(req.ResponseParameters),
			})
			if err != nil {
				writeErr(w, err)
				return
			}

			writeJSON(w, http.StatusOK, toRouteResponseWire(rr))
		},
		func() error { return h.ex.DeleteRouteResponse(r.Context(), apiID, routeID, id) },
	)
}

func (h *Handler) serveIntegrationResponses(w http.ResponseWriter, r *http.Request, apiID, integrationID string) {
	switch r.Method {
	case http.MethodGet:
		serveList(w, func() ([]driver.IntegrationResponse, string, error) {
			return h.ex.GetIntegrationResponses(r.Context(), apiID, integrationID, pageInput(r))
		}, toIntegrationResponseWire)
	case http.MethodPost:
		var req integrationResponseRequest
		if !decodeJSON(w, r, &req) {
			return
		}

		ir, err := h.ex.CreateIntegrationResponse(r.Context(), apiID, integrationID, &driver.CreateIntegrationResponseInput{
			IntegrationResponseKey: deref(req.IntegrationResponseKey), ContentHandlingStrategy: deref(req.ContentHandlingStrategy),
			ResponseParameters: req.ResponseParameters, ResponseTemplates: req.ResponseTemplates,
			TemplateSelectionExpression: deref(req.TemplateSelectionExpression),
		})
		if err != nil {
			writeErr(w, err)
			return
		}

		writeJSON(w, http.StatusCreated, toIntegrationResponseWire(ir))
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) serveIntegrationResponseItem(w http.ResponseWriter, r *http.Request, apiID, integrationID, id string) {
	serveItem(w, r,
		func() (*driver.IntegrationResponse, error) {
			return h.ex.GetIntegrationResponse(r.Context(), apiID, integrationID, id)
		},
		toIntegrationResponseWire,
		func() {
			var req integrationResponseRequest
			if !decodeJSON(w, r, &req) {
				return
			}

			ir, err := h.ex.UpdateIntegrationResponse(r.Context(), apiID, integrationID, id, &driver.UpdateIntegrationResponseInput{
				IntegrationResponseKey: req.IntegrationResponseKey, ContentHandlingStrategy: req.ContentHandlingStrategy,
				ResponseParameters: req.ResponseParameters, ResponseTemplates: req.ResponseTemplates,
				TemplateSelectionExpression: req.TemplateSelectionExpression,
			})
			if err != nil {
				writeErr(w, err)
				return
			}

			writeJSON(w, http.StatusOK, toIntegrationResponseWire(ir))
		},
		func() error { return h.ex.DeleteIntegrationResponse(r.Context(), apiID, integrationID, id) },
	)
}

func (h *Handler) serveModels(w http.ResponseWriter, r *http.Request, apiID string) {
	if !h.needExt(w) {
		return
	}

	switch r.Method {
	case http.MethodGet:
		serveList(w, func() ([]driver.Model, string, error) { return h.ex.GetModels(r.Context(), apiID, pageInput(r)) }, toModelWire)
	case http.MethodPost:
		var req modelRequest
		if !decodeJSON(w, r, &req) {
			return
		}

		md, err := h.ex.CreateModel(r.Context(), apiID, &driver.CreateModelInput{
			Name: deref(req.Name), ContentType: deref(req.ContentType), Description: deref(req.Description), Schema: deref(req.Schema),
		})
		if err != nil {
			writeErr(w, err)
			return
		}

		writeJSON(w, http.StatusCreated, toModelWire(md))
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) serveModelItem(w http.ResponseWriter, r *http.Request, apiID, id string) {
	if !h.needExt(w) {
		return
	}

	serveItem(w, r,
		func() (*driver.Model, error) { return h.ex.GetModel(r.Context(), apiID, id) },
		toModelWire,
		func() {
			var req modelRequest
			if !decodeJSON(w, r, &req) {
				return
			}

			md, err := h.ex.UpdateModel(r.Context(), apiID, id, &driver.UpdateModelInput{
				Name: req.Name, ContentType: req.ContentType, Description: req.Description, Schema: req.Schema,
			})
			if err != nil {
				writeErr(w, err)
				return
			}

			writeJSON(w, http.StatusOK, toModelWire(md))
		},
		func() error { return h.ex.DeleteModel(r.Context(), apiID, id) },
	)
}

// importAPI handles PUT /v2/apis (ImportApi) and PUT /v2/apis/{apiId}
// (ReimportApi).
func (h *Handler) importAPI(w http.ResponseWriter, r *http.Request, apiID string) {
	if !h.needExt(w) {
		return
	}

	var req importRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	q := r.URL.Query()

	var (
		res    *driver.ImportResult
		err    error
		status = http.StatusCreated
	)

	opts := driver.ImportOptions{BasePath: q.Get("basepath"), FailOnWarnings: strings.EqualFold(q.Get("failOnWarnings"), trueString)}

	if apiID == "" {
		res, err = h.ex.ImportAPI(r.Context(), req.Body, opts)
	} else {
		res, err = h.ex.ReimportAPI(r.Context(), apiID, req.Body, opts)
	}

	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, status, importResponse{apiResponse: toAPIResponse(res.API), Warnings: res.Warnings, ImportInfo: res.ImportInfo})
}

// exportAPI handles GET /v2/apis/{apiId}/exports/{specification}.
func (h *Handler) exportAPI(w http.ResponseWriter, r *http.Request, apiID, spec string) {
	if !h.needExt(w) {
		return
	}

	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	q := r.URL.Query()

	out, err := h.ex.ExportAPI(r.Context(), apiID, &driver.ExportInput{
		Specification: spec, OutputType: q.Get("outputType"), StageName: q.Get("stageName"),
		ExportVersion: q.Get("exportVersion"), IncludeExtensions: !strings.EqualFold(q.Get("includeExtensions"), falseString),
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	ct := contentTypeJSON
	if q.Get("outputType") == "YAML" {
		ct = "application/yaml"
	}

	w.Header().Set("Content-Type", ct)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out) //nolint:gosec // G705: an exported OpenAPI document served as JSON or YAML, never HTML
}
