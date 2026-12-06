package apigatewayv2

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
)

// serveAuthorizers handles /v2/apis/{apiId}/authorizers: GET=GetAuthorizers,
// POST=CreateAuthorizer.
func (h *Handler) serveAuthorizers(w http.ResponseWriter, r *http.Request, apiID string) {
	switch r.Method {
	case http.MethodGet:
		serveList(w,
			func() ([]driver.Authorizer, string, error) {
				return h.ag.GetAuthorizers(r.Context(), apiID, pageInput(r))
			},
			toAuthorizerResponse)
	case http.MethodPost:
		h.createAuthorizer(w, r, apiID)
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) createAuthorizer(w http.ResponseWriter, r *http.Request, apiID string) {
	var req authorizerRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	az, err := h.ag.CreateAuthorizer(r.Context(), apiID, &driver.CreateAuthorizerInput{
		Name: req.Name, AuthorizerType: req.AuthorizerType, AuthorizerURI: req.AuthorizerURI,
		AuthorizerCredentialsArn: req.AuthorizerCredentialsArn, IdentitySource: req.IdentitySource,
		IdentityValidationExpression:   req.IdentityValidationExpression,
		AuthorizerResultTTLInSeconds:   req.AuthorizerResultTTLInSeconds,
		JWTConfiguration:               jwtToDriver(req.JWTConfiguration),
		AuthorizerPayloadFormatVersion: req.AuthorizerPayloadFormatVersion,
		EnableSimpleResponses:          req.EnableSimpleResponses,
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusCreated, toAuthorizerResponse(az))
}

// serveAuthorizerItem handles /v2/apis/{apiId}/authorizers/{authorizerId}:
// GET, PATCH, DELETE.
func (h *Handler) serveAuthorizerItem(w http.ResponseWriter, r *http.Request, apiID, authorizerID string) {
	serveItem(w, r,
		func() (*driver.Authorizer, error) { return h.ag.GetAuthorizer(r.Context(), apiID, authorizerID) },
		toAuthorizerResponse,
		func() { h.updateAuthorizer(w, r, apiID, authorizerID) },
		func() error { return h.ag.DeleteAuthorizer(r.Context(), apiID, authorizerID) },
	)
}

func (h *Handler) updateAuthorizer(w http.ResponseWriter, r *http.Request, apiID, authorizerID string) {
	var req updateAuthorizerRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	az, err := h.ag.UpdateAuthorizer(r.Context(), apiID, authorizerID, &driver.UpdateAuthorizerInput{
		Name: req.Name, AuthorizerType: req.AuthorizerType, AuthorizerURI: req.AuthorizerURI,
		AuthorizerCredentialsArn: req.AuthorizerCredentialsArn, IdentitySource: req.IdentitySource,
		IdentityValidationExpression:   req.IdentityValidationExpression,
		AuthorizerResultTTLInSeconds:   req.AuthorizerResultTTLInSeconds,
		JWTConfiguration:               jwtToDriver(req.JWTConfiguration),
		AuthorizerPayloadFormatVersion: req.AuthorizerPayloadFormatVersion,
		EnableSimpleResponses:          req.EnableSimpleResponses,
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toAuthorizerResponse(az))
}
