package appsync

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/appsync/driver"
)

const (
	keyFunctionConfiguration = "functionConfiguration"
	functionSubPathLen       = 2
	keyDescription           = "description"
	keyMaxBatch              = "maxBatchSize"
)

// functionBody is the modeled subset of a Create/UpdateFunction request.
// syncConfig and anything else unmodeled rides in Extra.
type functionBody struct {
	Name                    string `json:"name"`
	Description             string `json:"description"`
	DataSourceName          string `json:"dataSourceName"`
	FunctionVersion         string `json:"functionVersion"`
	RequestMappingTemplate  string `json:"requestMappingTemplate"`
	ResponseMappingTemplate string `json:"responseMappingTemplate"`
	Code                    string `json:"code"`
	MaxBatchSize            int32  `json:"maxBatchSize"`
	Runtime                 *struct {
		Name           string `json:"name"`
		RuntimeVersion string `json:"runtimeVersion"`
	} `json:"runtime"`
}

//nolint:gochecknoglobals // immutable key set, read-only after init.
var functionModeledKeys = []string{
	keyName, keyDescription, keyDataSrc, "functionVersion", keyReqTmpl,
	keyRespTmpl, keyCode, keyMaxBatch, keyRuntime,
}

// serveFunctions routes /v1/apis/{apiId}/functions[/{functionId}[/resolvers]].
func (h *Handler) serveFunctions(w http.ResponseWriter, r *http.Request, apiID string, rest []string) {
	switch len(rest) {
	case 0:
		switch r.Method {
		case http.MethodPost:
			h.writeFunction(w, r, apiID, "", false)
		case http.MethodGet:
			h.listFunctions(w, r, apiID)
		default:
			methodNotAllowed(w)
		}
	case 1:
		h.serveFunctionItem(w, r, apiID, rest[0])
	case functionSubPathLen:
		if rest[1] != segResolvers {
			notFoundPath(w, r.URL.Path)

			return
		}

		h.listResolversByFunction(w, r, apiID, rest[0])
	default:
		notFoundPath(w, r.URL.Path)
	}
}

func (h *Handler) serveFunctionItem(w http.ResponseWriter, r *http.Request, apiID, id string) {
	switch r.Method {
	case http.MethodGet:
		out, err := h.as.GetFunction(r.Context(), apiID, id)
		if err != nil {
			writeErr(w, err)

			return
		}

		writeJSON(w, map[string]any{keyFunctionConfiguration: functionToWire(out)})
	case http.MethodPost:
		h.writeFunction(w, r, apiID, id, true)
	case http.MethodDelete:
		if err := h.as.DeleteFunction(r.Context(), apiID, id); err != nil {
			writeErr(w, err)

			return
		}

		writeJSON(w, map[string]any{})
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) writeFunction(w http.ResponseWriter, r *http.Request, apiID, id string, update bool) {
	raw, ok := decodeBodyMap(w, r)
	if !ok {
		return
	}

	var body functionBody
	if !unmarshalBody(w, raw, &body) {
		return
	}

	in := &driver.FunctionInput{
		APIID: apiID, FunctionID: id, Name: body.Name, Description: body.Description,
		DataSourceName: body.DataSourceName, FunctionVersion: body.FunctionVersion,
		RequestMappingTemplate: body.RequestMappingTemplate, ResponseMappingTemplate: body.ResponseMappingTemplate,
		Code: body.Code, MaxBatchSize: body.MaxBatchSize, Extra: extraFrom(raw, functionModeledKeys),
	}

	if body.Runtime != nil {
		in.RuntimeName, in.RuntimeVersion = body.Runtime.Name, body.Runtime.RuntimeVersion
	}

	var (
		out *driver.Function
		err error
	)

	if update {
		out, err = h.as.UpdateFunction(r.Context(), in)
	} else {
		out, err = h.as.CreateFunction(r.Context(), in)
	}

	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, map[string]any{keyFunctionConfiguration: functionToWire(out)})
}

func (h *Handler) listFunctions(w http.ResponseWriter, r *http.Request, apiID string) {
	fs, next, err := h.as.ListFunctions(r.Context(), apiID, pageFromQuery(r))
	if err != nil {
		writeErr(w, err)

		return
	}

	items := make([]map[string]any, 0, len(fs))
	for i := range fs {
		items = append(items, functionToWire(&fs[i]))
	}

	writeJSON(w, withNext(map[string]any{segFunctions: items}, next))
}

func (h *Handler) listResolversByFunction(w http.ResponseWriter, r *http.Request, apiID, functionID string) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)

		return
	}

	rs, next, err := h.as.ListResolversByFunction(r.Context(), apiID, functionID, pageFromQuery(r))
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, withNext(map[string]any{keyResolvers: resolversToWire(rs)}, next))
}

// functionToWire renders a Function as its restJson1 FunctionConfiguration.
func functionToWire(f *driver.Function) map[string]any {
	out := map[string]any{}
	for k, v := range f.Extra {
		out[k] = v
	}

	out["functionId"] = f.FunctionID
	out["functionArn"] = f.FunctionArn
	out[keyName] = f.Name
	out[keyDataSrc] = f.DataSourceName

	setIf(out, keyDescription, f.Description)
	setIf(out, "functionVersion", f.FunctionVersion)
	setIf(out, keyReqTmpl, f.RequestMappingTemplate)
	setIf(out, keyRespTmpl, f.ResponseMappingTemplate)
	setIf(out, keyCode, f.Code)

	if f.RuntimeName != "" {
		out[keyRuntime] = runtimeToWire(f.RuntimeName, f.RuntimeVersion)
	}

	if f.MaxBatchSize != 0 {
		out[keyMaxBatch] = f.MaxBatchSize
	}

	return out
}
