package lambda

import (
	"context"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	sdrv "github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// functionURLManager is the AWS-specific Lambda Function URL surface. Function
// URLs aren't part of the portable Serverless driver, so the handler
// type-asserts for it rather than requiring every cloud to implement it.
type functionURLManager interface {
	CreateFunctionURLConfig(ctx context.Context, cfg sdrv.FunctionURLConfig) (*sdrv.FunctionURLConfig, error)
	GetFunctionURLConfig(ctx context.Context, functionName, qualifier string) (*sdrv.FunctionURLConfig, error)
	UpdateFunctionURLConfig(ctx context.Context, cfg sdrv.FunctionURLConfig) (*sdrv.FunctionURLConfig, error)
	DeleteFunctionURLConfig(ctx context.Context, functionName, qualifier string) error
	ListFunctionURLConfigs(ctx context.Context, functionName string) ([]sdrv.FunctionURLConfig, error)
}

// functionURLResolver is the AWS-specific surface behind an invoke made
// through a generated Function URL's host, rather than the control-plane path
// every other Lambda operation uses. Asserted the same way as
// functionURLManager.
type functionURLResolver interface {
	ResolveFunctionURL(ctx context.Context, host string) (*sdrv.FunctionURLConfig, error)
	ResolveFunctionURLRequest(ctx context.Context, host string) (*sdrv.FunctionURLRequest, error)
}

// corsJSON is the AWS Cors shape shared by the Function URL request and response.
type corsJSON struct {
	AllowCredentials bool     `json:"AllowCredentials,omitempty"`
	AllowHeaders     []string `json:"AllowHeaders,omitempty"`
	AllowMethods     []string `json:"AllowMethods,omitempty"`
	AllowOrigins     []string `json:"AllowOrigins,omitempty"`
	ExposeHeaders    []string `json:"ExposeHeaders,omitempty"`
	MaxAge           int      `json:"MaxAge,omitempty"`
}

// functionURLRequest is the body of Create/UpdateFunctionUrlConfig.
type functionURLRequest struct {
	AuthType   string    `json:"AuthType"`
	InvokeMode string    `json:"InvokeMode"`
	Cors       *corsJSON `json:"Cors"`
}

// functionURLResponse is the AWS FunctionUrlConfig shape.
type functionURLResponse struct {
	FunctionArn      string    `json:"FunctionArn"`
	FunctionURL      string    `json:"FunctionUrl"`
	AuthType         string    `json:"AuthType"`
	InvokeMode       string    `json:"InvokeMode,omitempty"`
	Cors             *corsJSON `json:"Cors,omitempty"`
	CreationTime     string    `json:"CreationTime,omitempty"`
	LastModifiedTime string    `json:"LastModifiedTime,omitempty"`
}

// listFunctionURLConfigsResponse is the ListFunctionUrlConfigs envelope.
type listFunctionURLConfigsResponse struct {
	FunctionURLConfigs []functionURLResponse `json:"FunctionUrlConfigs"`
}

func toCorsJSON(c *sdrv.FunctionURLCors) *corsJSON {
	if c == nil {
		return nil
	}

	return &corsJSON{
		AllowCredentials: c.AllowCredentials,
		AllowHeaders:     c.AllowHeaders,
		AllowMethods:     c.AllowMethods,
		AllowOrigins:     c.AllowOrigins,
		ExposeHeaders:    c.ExposeHeaders,
		MaxAge:           c.MaxAge,
	}
}

func toCorsDriver(c *corsJSON) *sdrv.FunctionURLCors {
	if c == nil {
		return nil
	}

	return &sdrv.FunctionURLCors{
		AllowCredentials: c.AllowCredentials,
		AllowHeaders:     c.AllowHeaders,
		AllowMethods:     c.AllowMethods,
		AllowOrigins:     c.AllowOrigins,
		ExposeHeaders:    c.ExposeHeaders,
		MaxAge:           c.MaxAge,
	}
}

func toFunctionURLResponse(u *sdrv.FunctionURLConfig) functionURLResponse {
	return functionURLResponse{
		FunctionArn:      u.FunctionArn,
		FunctionURL:      u.FunctionURL,
		AuthType:         u.AuthType,
		InvokeMode:       u.InvokeMode,
		Cors:             toCorsJSON(u.Cors),
		CreationTime:     u.CreationTime,
		LastModifiedTime: u.LastModified,
	}
}

// serveFunctionURL dispatches the Lambda Function URL API under
// /2021-10-31/functions/{name}/url (create/get/update/delete) and
// /2021-10-31/functions/{name}/urls (list).
func (h *Handler) serveFunctionURL(w http.ResponseWriter, r *http.Request, op opID, a *opArgs) {
	mgr, ok := h.fn.(functionURLManager)
	if !ok {
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, awsjson.ReasonNotSupported, "function urls not supported"))
		return
	}

	if a.name == "" {
		writeErr(w, cerrors.New(cerrors.NotFound, "unsupported Lambda path"))
		return
	}

	switch a.parts[1] {
	case subURL:
		serveFunctionURLItem(w, r, op, mgr, a.name, a.qualifier)
	case subURLs:
		listFunctionURLConfigs(w, r, op, mgr, a.name)
	default:
		writeErr(w, cerrors.New(cerrors.NotFound, "unsupported Lambda path"))
	}
}

// serveFunctionURLItem handles POST/GET/PUT/DELETE on .../{name}/url. All four
// operations accept the target qualifier ("" and "$LATEST" both mean the
// unqualified $LATEST URL) as the Qualifier query parameter, not the body.
func serveFunctionURLItem(w http.ResponseWriter, r *http.Request, op opID, mgr functionURLManager, name, qualifier string) {
	switch op {
	case opCreateFunctionURLConfig:
		writeFunctionURL(w, r, mgr.CreateFunctionURLConfig, name, qualifier, http.StatusCreated)
	case opUpdateFunctionURLConfig:
		writeFunctionURL(w, r, mgr.UpdateFunctionURLConfig, name, qualifier, http.StatusOK)
	case opGetFunctionURLConfig:
		u, err := mgr.GetFunctionURLConfig(r.Context(), name, qualifier)
		if err != nil {
			writeErr(w, err)
			return
		}

		writeJSON(w, http.StatusOK, toFunctionURLResponse(u))
	case opDeleteFunctionURLConfig:
		if err := mgr.DeleteFunctionURLConfig(r.Context(), name, qualifier); err != nil {
			writeErr(w, err)
			return
		}

		w.WriteHeader(http.StatusNoContent)
	default:
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, awsjson.ReasonMethodNotAllowed, "method not allowed"))
	}
}

// writeFunctionURL decodes a create/update body and writes the result. The op
// (create vs update) is supplied as fn so both share the decode/encode path.
func writeFunctionURL(
	w http.ResponseWriter, r *http.Request,
	fn func(context.Context, sdrv.FunctionURLConfig) (*sdrv.FunctionURLConfig, error),
	name, qualifier string, status int,
) {
	var req functionURLRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	u, err := fn(r.Context(), sdrv.FunctionURLConfig{
		FunctionName: name,
		Qualifier:    qualifier,
		AuthType:     req.AuthType,
		InvokeMode:   req.InvokeMode,
		Cors:         toCorsDriver(req.Cors),
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, status, toFunctionURLResponse(u))
}

func listFunctionURLConfigs(w http.ResponseWriter, r *http.Request, op opID, mgr functionURLManager, name string) {
	if op != opListFunctionURLConfigs {
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, awsjson.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	urls, err := mgr.ListFunctionURLConfigs(r.Context(), name)
	if err != nil {
		writeErr(w, err)
		return
	}

	out := listFunctionURLConfigsResponse{FunctionURLConfigs: make([]functionURLResponse, 0, len(urls))}
	for i := range urls {
		out.FunctionURLConfigs = append(out.FunctionURLConfigs, toFunctionURLResponse(&urls[i]))
	}

	writeJSON(w, http.StatusOK, out)
}
