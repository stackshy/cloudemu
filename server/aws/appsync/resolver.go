package appsync

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/appsync/driver"
)

// resolverBody is the modeled subset of a Create/UpdateResolver request.
// cachingConfig, syncConfig, metricsConfig and anything else ride in Extra.
type resolverBody struct {
	FieldName               string `json:"fieldName"`
	Kind                    string `json:"kind"`
	DataSourceName          string `json:"dataSourceName"`
	RequestMappingTemplate  string `json:"requestMappingTemplate"`
	ResponseMappingTemplate string `json:"responseMappingTemplate"`
	Code                    string `json:"code"`
	MaxBatchSize            int32  `json:"maxBatchSize"`
	Runtime                 *struct {
		Name           string `json:"name"`
		RuntimeVersion string `json:"runtimeVersion"`
	} `json:"runtime"`
	PipelineConfig *struct {
		Functions []string `json:"functions"`
	} `json:"pipelineConfig"`
}

//nolint:gochecknoglobals // immutable key set, read-only after init.
var resolverModeledKeys = []string{
	"fieldName", "kind", "dataSourceName", "requestMappingTemplate", "responseMappingTemplate",
	"code", "maxBatchSize", "runtime", "pipelineConfig",
}

// serveResolvers routes /v1/apis/{apiId}/types/{typeName}/resolvers[/{fieldName}].
func (h *Handler) serveResolvers(w http.ResponseWriter, r *http.Request, apiID, typeName string, rest []string) {
	switch len(rest) {
	case 0:
		switch r.Method {
		case http.MethodPost:
			h.writeResolver(w, r, apiID, typeName, "", false)
		case http.MethodGet:
			h.listResolvers(w, r, apiID, typeName)
		default:
			methodNotAllowed(w)
		}
	case 1:
		switch r.Method {
		case http.MethodGet:
			h.getResolver(w, r, apiID, typeName, rest[0])
		case http.MethodPost:
			h.writeResolver(w, r, apiID, typeName, rest[0], true)
		case http.MethodDelete:
			if err := h.as.DeleteResolver(r.Context(), apiID, typeName, rest[0]); err != nil {
				writeErr(w, err)

				return
			}

			writeJSON(w, map[string]any{})
		default:
			methodNotAllowed(w)
		}
	default:
		notFoundPath(w, r.URL.Path)
	}
}

// writeResolver handles CreateResolver (field in the body) and UpdateResolver
// (field in the path).
func (h *Handler) writeResolver(w http.ResponseWriter, r *http.Request, apiID, typeName, field string, update bool) {
	raw, ok := decodeBodyMap(w, r)
	if !ok {
		return
	}

	var body resolverBody
	if !unmarshalBody(w, raw, &body) {
		return
	}

	in := &driver.ResolverInput{
		APIID:                   apiID,
		TypeName:                typeName,
		FieldName:               field,
		Kind:                    body.Kind,
		DataSourceName:          body.DataSourceName,
		RequestMappingTemplate:  body.RequestMappingTemplate,
		ResponseMappingTemplate: body.ResponseMappingTemplate,
		Code:                    body.Code,
		MaxBatchSize:            body.MaxBatchSize,
		Extra:                   extraFrom(raw, resolverModeledKeys),
	}

	if body.Runtime != nil {
		in.RuntimeName, in.RuntimeVersion = body.Runtime.Name, body.Runtime.RuntimeVersion
	}

	if body.PipelineConfig != nil {
		in.PipelineFunctions = body.PipelineConfig.Functions
	}

	var (
		out *driver.Resolver
		err error
	)

	if update {
		out, err = h.as.UpdateResolver(r.Context(), in)
	} else {
		in.FieldName = body.FieldName
		out, err = h.as.CreateResolver(r.Context(), in)
	}

	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, map[string]any{keyResolver: resolverToWire(out)})
}

func (h *Handler) getResolver(w http.ResponseWriter, r *http.Request, apiID, typeName, field string) {
	out, err := h.as.GetResolver(r.Context(), apiID, typeName, field)
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, map[string]any{keyResolver: resolverToWire(out)})
}

func (h *Handler) listResolvers(w http.ResponseWriter, r *http.Request, apiID, typeName string) {
	rs, next, err := h.as.ListResolvers(r.Context(), apiID, typeName, pageFromQuery(r))
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, withNext(map[string]any{keyResolvers: resolversToWire(rs)}, next))
}

// serveFunctions routes /v1/apis/{apiId}/functions/{functionId}/resolvers, the
// only function-scoped route this handler serves.
func (h *Handler) serveFunctions(w http.ResponseWriter, r *http.Request, apiID string, rest []string) {
	if len(rest) != 2 || rest[1] != segResolvers {
		notFoundPath(w, r.URL.Path)

		return
	}

	if r.Method != http.MethodGet {
		methodNotAllowed(w)

		return
	}

	rs, next, err := h.as.ListResolversByFunction(r.Context(), apiID, rest[0], pageFromQuery(r))
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, withNext(map[string]any{keyResolvers: resolversToWire(rs)}, next))
}

func resolversToWire(rs []driver.Resolver) []map[string]any {
	out := make([]map[string]any, 0, len(rs))
	for i := range rs {
		out = append(out, resolverToWire(&rs[i]))
	}

	return out
}

// resolverToWire renders a Resolver as its restJson1 object. Extra is emitted
// first so the computed fields always win.
func resolverToWire(r *driver.Resolver) map[string]any {
	out := map[string]any{}
	for k, v := range r.Extra {
		out[k] = v
	}

	out[keyTypeName] = r.TypeName
	out["fieldName"] = r.FieldName
	out["resolverArn"] = r.ResolverArn
	out["kind"] = r.Kind

	setIf(out, "dataSourceName", r.DataSourceName)
	setIf(out, "requestMappingTemplate", r.RequestMappingTemplate)
	setIf(out, "responseMappingTemplate", r.ResponseMappingTemplate)
	setIf(out, "code", r.Code)

	if r.RuntimeName != "" {
		out["runtime"] = map[string]string{keyName: r.RuntimeName, "runtimeVersion": r.RuntimeVersion}
	}

	if r.Kind == driver.ResolverPipeline {
		out["pipelineConfig"] = map[string][]string{"functions": append([]string{}, r.PipelineFunctions...)}
	}

	if r.MaxBatchSize != 0 {
		out["maxBatchSize"] = r.MaxBatchSize
	}

	return out
}

func setIf(m map[string]any, key, val string) {
	if val != "" {
		m[key] = val
	}
}
