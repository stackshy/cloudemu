package apigatewayv2

import (
	"context"
	"regexp"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
)

const (
	contentConvertBinary = "CONVERT_TO_BINARY"
	contentConvertText   = "CONVERT_TO_TEXT"
	maxResponseKeyLen    = 128
)

var (
	respParamKeyRe   = regexp.MustCompile(`^method\.response\.header\.[A-Za-z0-9_.-]+$`)
	respParamValueRe = regexp.MustCompile(`^('[^']*'|integration\.response\.header\.[A-Za-z0-9_.-]+|integration\.response\.body\..+)$`)
)

// webSocketOnly rejects the WebSocket-only sub-APIs on an HTTP API.
func webSocketOnly(ad *apiData, what string) error {
	if ad.api.ProtocolType != driver.ProtocolWebSocket {
		return badRequest("%s are only supported for WEBSOCKET APIs", what)
	}

	return nil
}

func validateResponseKey(key string) error {
	if key == "" || len(key) > maxResponseKeyLen {
		return badRequest("Response key must be between 1 and %d characters", maxResponseKeyLen)
	}

	return nil
}

func copyParamsMap(in map[string]driver.ParamConstraint) map[string]driver.ParamConstraint {
	return copyParams(in)
}

func copyRouteResp(r *driver.RouteResponse) driver.RouteResponse {
	out := *r
	out.ResponseModels = copyStrMap(r.ResponseModels)
	out.ResponseParameters = copyParamsMap(r.ResponseParameters)

	return out
}

func copyIntegrationResp(r *driver.IntegrationResponse) driver.IntegrationResponse {
	out := *r
	out.ResponseParameters = copyStrMap(r.ResponseParameters)
	out.ResponseTemplates = copyStrMap(r.ResponseTemplates)

	return out
}

func copyRouteResps(in map[string]map[string]*driver.RouteResponse) map[string]map[string]*driver.RouteResponse {
	out := make(map[string]map[string]*driver.RouteResponse, len(in))

	for rid, set := range in {
		cp := make(map[string]*driver.RouteResponse, len(set))

		for id, r := range set {
			c := copyRouteResp(r)
			cp[id] = &c
		}

		out[rid] = cp
	}

	return out
}

func copyIntegrationResps(in map[string]map[string]*driver.IntegrationResponse) map[string]map[string]*driver.IntegrationResponse {
	out := make(map[string]map[string]*driver.IntegrationResponse, len(in))

	for iid, set := range in {
		cp := make(map[string]*driver.IntegrationResponse, len(set))

		for id, r := range set {
			c := copyIntegrationResp(r)
			cp[id] = &c
		}

		out[iid] = cp
	}

	return out
}

// editRouteAPI is editAPI for a route response write: inside the edit the
// route must exist and the API must be WebSocket.
func (m *Mock) editRouteAPI(ad *apiData, routeID string, fn func(*apiData) error) error {
	return m.editAPI(ad, func(ad *apiData) error {
		if _, ok := ad.routes[routeID]; !ok {
			return cerrors.Newf(cerrors.NotFound, "Invalid route identifier specified %s", routeID)
		}

		if err := webSocketOnly(ad, "Route responses"); err != nil {
			return err
		}

		return fn(ad)
	})
}

// CreateRouteResponse adds a response to a WebSocket route.
func (m *Mock) CreateRouteResponse(
	_ context.Context, apiID, routeID string, in *driver.CreateRouteResponseInput,
) (*driver.RouteResponse, error) {
	if err := validateResponseKey(in.RouteResponseKey); err != nil {
		return nil, err
	}

	ad, err := m.getAPI(apiID)
	if err != nil {
		return nil, err
	}

	var result *driver.RouteResponse

	err = m.editRouteAPI(ad, routeID, func(ad *apiData) error {
		set := ad.routeResps[routeID]
		if set == nil {
			set = map[string]*driver.RouteResponse{}
			ad.routeResps[routeID] = set
		}

		if routeRespKeyTaken(set, in.RouteResponseKey, "") {
			return cerrors.Newf(cerrors.AlreadyExists, "Route response key already exists: %s", in.RouteResponseKey)
		}

		rr := &driver.RouteResponse{
			RouteResponseID: genID(), RouteResponseKey: in.RouteResponseKey,
			ModelSelectionExpression: in.ModelSelectionExpression,
			ResponseModels:           copyStrMap(in.ResponseModels), ResponseParameters: copyParamsMap(in.ResponseParameters),
		}
		set[rr.RouteResponseID] = rr
		out := copyRouteResp(rr)

		result = &out

		return nil
	})

	return result, err
}

func routeRespKeyTaken(set map[string]*driver.RouteResponse, key, except string) bool {
	for id, r := range set {
		if id != except && r.RouteResponseKey == key {
			return true
		}
	}

	return false
}

// findRouteResp returns the stored response under ad's lock.
func findRouteResp(ad *apiData, routeID, id string) (*driver.RouteResponse, error) {
	if _, ok := ad.routes[routeID]; !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "Invalid route identifier specified %s", routeID)
	}

	rr, ok := ad.routeResps[routeID][id]
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "Invalid route response identifier specified %s", id)
	}

	return rr, nil
}

// GetRouteResponse returns one route response.
func (m *Mock) GetRouteResponse(_ context.Context, apiID, routeID, id string) (*driver.RouteResponse, error) {
	ad, err := m.getAPI(apiID)
	if err != nil {
		return nil, err
	}

	rr, err := findRouteResp(ad, routeID, id)
	if err != nil {
		return nil, err
	}

	out := copyRouteResp(rr)

	return &out, nil
}

// listChildren lists one page of the responses hanging off a route or
// integration. check verifies the parent exists under the read lock.
func listChildren[V, T any](
	m *Mock, apiID string, check func(*apiData) error, pick func(*apiData) map[string]*V,
	render func(*V) T, less func(a, b T) bool, page *driver.PageInput,
) (items []T, next string, err error) {
	ad, err := m.getAPI(apiID)
	if err != nil {
		return nil, "", err
	}

	if err := check(ad); err != nil {
		return nil, "", err
	}

	src := pick(ad)
	all := make([]T, 0, len(src))

	for _, v := range src {
		all = append(all, render(v))
	}

	return pageOf(all, less, page)
}

// GetRouteResponses lists one page of a route's responses, ordered by id.
func (m *Mock) GetRouteResponses(
	_ context.Context, apiID, routeID string, page *driver.PageInput,
) ([]driver.RouteResponse, string, error) {
	return listChildren(m, apiID, routeExists(routeID), routeRespsOf(routeID), copyRouteResp, routeRespLess, page)
}

func routeExists(routeID string) func(*apiData) error {
	return func(ad *apiData) error {
		if _, ok := ad.routes[routeID]; !ok {
			return cerrors.Newf(cerrors.NotFound, "Invalid route identifier specified %s", routeID)
		}

		return nil
	}
}

func routeRespsOf(routeID string) func(*apiData) map[string]*driver.RouteResponse {
	return func(ad *apiData) map[string]*driver.RouteResponse { return ad.routeResps[routeID] }
}

func routeRespLess(a, b driver.RouteResponse) bool { return a.RouteResponseID < b.RouteResponseID }

// UpdateRouteResponse applies the non-nil fields of in to a route response.
func (m *Mock) UpdateRouteResponse(
	_ context.Context, apiID, routeID, id string, in *driver.UpdateRouteResponseInput,
) (*driver.RouteResponse, error) {
	ad, err := m.getAPI(apiID)
	if err != nil {
		return nil, err
	}

	var result *driver.RouteResponse

	editErr := m.editRouteAPI(ad, routeID, func(ad *apiData) error {
		rr, err := findRouteResp(ad, routeID, id)
		if err != nil {
			return err
		}

		next := copyRouteResp(rr)
		setString(&next.RouteResponseKey, in.RouteResponseKey)
		setString(&next.ModelSelectionExpression, in.ModelSelectionExpression)

		if in.ResponseModels != nil {
			next.ResponseModels = copyStrMap(in.ResponseModels)
		}

		if in.ResponseParameters != nil {
			next.ResponseParameters = copyParamsMap(in.ResponseParameters)
		}

		if err := validateResponseKey(next.RouteResponseKey); err != nil {
			return err
		}

		if routeRespKeyTaken(ad.routeResps[routeID], next.RouteResponseKey, id) {
			return cerrors.Newf(cerrors.AlreadyExists, "Route response key already exists: %s", next.RouteResponseKey)
		}

		*rr = next
		out := copyRouteResp(rr)

		result = &out

		return nil
	})

	return result, editErr
}

// DeleteRouteResponse removes a route response.
func (m *Mock) DeleteRouteResponse(_ context.Context, apiID, routeID, id string) error {
	ad, err := m.getAPI(apiID)
	if err != nil {
		return err
	}

	return m.editAPI(ad, func(ad *apiData) error {
		if _, err := findRouteResp(ad, routeID, id); err != nil {
			return err
		}

		delete(ad.routeResps[routeID], id)

		return nil
	})
}

// validateIntegrationResponseFields checks the content handling strategy and
// response parameter expressions of an integration response.
func validateIntegrationResponseFields(r *driver.IntegrationResponse) error {
	if err := validateResponseKey(r.IntegrationResponseKey); err != nil {
		return err
	}

	switch r.ContentHandlingStrategy {
	case "", contentConvertBinary, contentConvertText:
	default:
		return badRequest("Invalid content handling strategy specified: %s", r.ContentHandlingStrategy)
	}

	for k, v := range r.ResponseParameters {
		if !respParamKeyRe.MatchString(k) {
			return badRequest("Invalid mapping expression parameter specified: %s", k)
		}

		if !respParamValueRe.MatchString(v) || strings.HasPrefix(v, "$") {
			return badRequest("Invalid mapping expression specified: %s", v)
		}
	}

	return nil
}

// editIntegrationAPI is editRouteAPI for an integration response write.
func (m *Mock) editIntegrationAPI(ad *apiData, integrationID string, fn func(*apiData) error) error {
	return m.editAPI(ad, func(ad *apiData) error {
		if _, ok := ad.integrations[integrationID]; !ok {
			return cerrors.Newf(cerrors.NotFound, "Invalid integration identifier specified %s", integrationID)
		}

		if err := webSocketOnly(ad, "Integration responses"); err != nil {
			return err
		}

		return fn(ad)
	})
}

// CreateIntegrationResponse adds a response to a WebSocket integration.
func (m *Mock) CreateIntegrationResponse(
	_ context.Context, apiID, integrationID string, in *driver.CreateIntegrationResponseInput,
) (*driver.IntegrationResponse, error) {
	ir := &driver.IntegrationResponse{
		IntegrationResponseID: genID(), IntegrationResponseKey: in.IntegrationResponseKey,
		ContentHandlingStrategy: in.ContentHandlingStrategy, ResponseParameters: copyStrMap(in.ResponseParameters),
		ResponseTemplates: copyStrMap(in.ResponseTemplates), TemplateSelectionExpression: in.TemplateSelectionExpression,
	}

	if err := validateIntegrationResponseFields(ir); err != nil {
		return nil, err
	}

	ad, err := m.getAPI(apiID)
	if err != nil {
		return nil, err
	}

	var result *driver.IntegrationResponse

	err = m.editIntegrationAPI(ad, integrationID, func(ad *apiData) error {
		set := ad.integrationResps[integrationID]
		if set == nil {
			set = map[string]*driver.IntegrationResponse{}
			ad.integrationResps[integrationID] = set
		}

		if integrationRespKeyTaken(set, ir.IntegrationResponseKey, "") {
			return cerrors.Newf(cerrors.AlreadyExists, "Integration response key already exists: %s", ir.IntegrationResponseKey)
		}

		set[ir.IntegrationResponseID] = ir
		out := copyIntegrationResp(ir)

		result = &out

		return nil
	})

	return result, err
}

func integrationRespKeyTaken(set map[string]*driver.IntegrationResponse, key, except string) bool {
	for id, r := range set {
		if id != except && r.IntegrationResponseKey == key {
			return true
		}
	}

	return false
}

func findIntegrationResp(ad *apiData, integrationID, id string) (*driver.IntegrationResponse, error) {
	if _, ok := ad.integrations[integrationID]; !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "Invalid integration identifier specified %s", integrationID)
	}

	ir, ok := ad.integrationResps[integrationID][id]
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "Invalid integration response identifier specified %s", id)
	}

	return ir, nil
}

// GetIntegrationResponse returns one integration response.
func (m *Mock) GetIntegrationResponse(_ context.Context, apiID, integrationID, id string) (*driver.IntegrationResponse, error) {
	ad, err := m.getAPI(apiID)
	if err != nil {
		return nil, err
	}

	ir, err := findIntegrationResp(ad, integrationID, id)
	if err != nil {
		return nil, err
	}

	out := copyIntegrationResp(ir)

	return &out, nil
}

// GetIntegrationResponses lists one page of an integration's responses.
func (m *Mock) GetIntegrationResponses(
	_ context.Context, apiID, integrationID string, page *driver.PageInput,
) ([]driver.IntegrationResponse, string, error) {
	return listChildren(m, apiID, integrationExists(integrationID), integrationRespsOf(integrationID),
		copyIntegrationResp, func(a, b driver.IntegrationResponse) bool { return a.IntegrationResponseID < b.IntegrationResponseID }, page)
}

func integrationExists(integrationID string) func(*apiData) error {
	return func(ad *apiData) error {
		if _, ok := ad.integrations[integrationID]; !ok {
			return cerrors.Newf(cerrors.NotFound, "Invalid integration identifier specified %s", integrationID)
		}

		return nil
	}
}

func integrationRespsOf(integrationID string) func(*apiData) map[string]*driver.IntegrationResponse {
	return func(ad *apiData) map[string]*driver.IntegrationResponse { return ad.integrationResps[integrationID] }
}

// UpdateIntegrationResponse applies the non-nil fields of in.
func (m *Mock) UpdateIntegrationResponse(
	_ context.Context, apiID, integrationID, id string, in *driver.UpdateIntegrationResponseInput,
) (*driver.IntegrationResponse, error) {
	ad, err := m.getAPI(apiID)
	if err != nil {
		return nil, err
	}

	var result *driver.IntegrationResponse

	editErr := m.editIntegrationAPI(ad, integrationID, func(ad *apiData) error {
		ir, err := findIntegrationResp(ad, integrationID, id)
		if err != nil {
			return err
		}

		next := copyIntegrationResp(ir)
		setString(&next.IntegrationResponseKey, in.IntegrationResponseKey)
		setString(&next.ContentHandlingStrategy, in.ContentHandlingStrategy)
		setString(&next.TemplateSelectionExpression, in.TemplateSelectionExpression)

		if in.ResponseParameters != nil {
			next.ResponseParameters = copyStrMap(in.ResponseParameters)
		}

		if in.ResponseTemplates != nil {
			next.ResponseTemplates = copyStrMap(in.ResponseTemplates)
		}

		if err := validateIntegrationResponseFields(&next); err != nil {
			return err
		}

		if integrationRespKeyTaken(ad.integrationResps[integrationID], next.IntegrationResponseKey, id) {
			return cerrors.Newf(cerrors.AlreadyExists, "Integration response key already exists: %s", next.IntegrationResponseKey)
		}

		*ir = next
		out := copyIntegrationResp(ir)

		result = &out

		return nil
	})

	return result, editErr
}

// DeleteIntegrationResponse removes an integration response.
func (m *Mock) DeleteIntegrationResponse(_ context.Context, apiID, integrationID, id string) error {
	ad, err := m.getAPI(apiID)
	if err != nil {
		return err
	}

	return m.editAPI(ad, func(ad *apiData) error {
		if _, err := findIntegrationResp(ad, integrationID, id); err != nil {
			return err
		}

		delete(ad.integrationResps[integrationID], id)

		return nil
	})
}
