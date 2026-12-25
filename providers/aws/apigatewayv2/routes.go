package apigatewayv2

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
)

// CreateRoute creates a Route on an API.
func (m *Mock) CreateRoute(_ context.Context, apiID string, in *driver.CreateRouteInput) (*driver.Route, error) {
	ad, err := m.getAPI(apiID)
	if err != nil {
		return nil, err
	}

	var result *driver.Route

	editErr := m.editAPI(ad, func(ad *apiData) error {
		protocol := ad.api.ProtocolType
		authType := orDefault(in.AuthorizationType, defaultAuthorizationType)

		if err := validateRouteKey(protocol, in.RouteKey); err != nil {
			return err
		}

		if err := validateAuthorizationType(protocol, authType); err != nil {
			return err
		}

		if err := validateRouteAuthorizer(ad, authType, in.AuthorizerID); err != nil {
			return err
		}

		if err := validateRouteTarget(ad, in.Target); err != nil {
			return err
		}

		if err := checkRouteKeyFree(ad, in.RouteKey, ""); err != nil {
			return err
		}

		rt := &driver.Route{
			RouteID: genID(), RouteKey: in.RouteKey, Target: in.Target,
			AuthorizationType:   authType,
			APIKeyRequired:      in.APIKeyRequired,
			AuthorizerID:        in.AuthorizerID,
			AuthorizationScopes: append([]string(nil), in.AuthorizationScopes...),
			OperationName:       in.OperationName,

			RouteResponseSelectionExpression: in.RouteResponseSelectionExpression,
			ModelSelectionExpression:         in.ModelSelectionExpression,
			RequestModels:                    copyStrMap(in.RequestModels),
			RequestParameters:                copyParams(in.RequestParameters),
		}
		ad.routes[rt.RouteID] = rt
		m.autoDeploy(ad)

		out := copyRoute(rt)

		result = &out

		return nil
	})

	return result, editErr
}

// GetRoute returns a single Route.
func (m *Mock) GetRoute(_ context.Context, apiID, routeID string) (*driver.Route, error) {
	ad, err := m.getAPI(apiID)
	if err != nil {
		return nil, err
	}

	rt, ok := ad.routes[routeID]
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "Invalid route identifier specified %s", routeID)
	}

	out := copyRoute(rt)

	return &out, nil
}

// GetRoutes lists one page of an API's Routes, ordered by id.
func (m *Mock) GetRoutes(_ context.Context, apiID string, page *driver.PageInput) ([]driver.Route, string, error) {
	return listPage(m, apiID, func(ad *apiData) map[string]*driver.Route { return ad.routes }, copyRoute,
		func(a, b driver.Route) bool { return a.RouteID < b.RouteID }, page)
}

// UpdateRoute applies the non-nil fields of in to a stored Route (PATCH).
func (m *Mock) UpdateRoute(_ context.Context, apiID, routeID string, in *driver.UpdateRouteInput) (*driver.Route, error) {
	ad, err := m.getAPI(apiID)
	if err != nil {
		return nil, err
	}

	var result *driver.Route

	editErr := m.editAPI(ad, func(ad *apiData) error {
		rt, ok := ad.routes[routeID]
		if !ok {
			return cerrors.Newf(cerrors.NotFound, "Invalid route identifier specified %s", routeID)
		}

		next := copyRoute(rt)
		setString(&next.RouteKey, in.RouteKey)
		setString(&next.Target, in.Target)
		setString(&next.AuthorizationType, in.AuthorizationType)
		setString(&next.AuthorizerID, in.AuthorizerID)
		setString(&next.OperationName, in.OperationName)
		setBool(&next.APIKeyRequired, in.APIKeyRequired)

		setString(&next.RouteResponseSelectionExpression, in.RouteResponseSelectionExpression)
		setString(&next.ModelSelectionExpression, in.ModelSelectionExpression)

		if in.RequestModels != nil {
			next.RequestModels = copyStrMap(in.RequestModels)
		}

		if in.RequestParameters != nil {
			next.RequestParameters = copyParams(in.RequestParameters)
		}

		if in.AuthorizationScopes != nil {
			next.AuthorizationScopes = append([]string(nil), in.AuthorizationScopes...)
		}

		if err := validateRouteUpdate(ad, rt, &next); err != nil {
			return err
		}

		*rt = next

		m.autoDeploy(ad)

		out := copyRoute(rt)

		result = &out

		return nil
	})

	return result, editErr
}

// DeleteRoute removes a Route.
func (m *Mock) DeleteRoute(_ context.Context, apiID, routeID string) error {
	ad, err := m.getAPI(apiID)
	if err != nil {
		return err
	}

	return m.editAPI(ad, func(ad *apiData) error {
		if _, ok := ad.routes[routeID]; !ok {
			return cerrors.Newf(cerrors.NotFound, "Invalid route identifier specified %s", routeID)
		}

		delete(ad.routes, routeID)
		delete(ad.routeResps, routeID)
		m.autoDeploy(ad)

		return nil
	})
}

// validateRouteUpdate checks the route an UpdateRoute would produce. A managed
// (quick-create) route keeps its route key.
func validateRouteUpdate(ad *apiData, cur, next *driver.Route) error {
	protocol := ad.api.ProtocolType

	if next.RouteKey != cur.RouteKey {
		if cur.APIGatewayManaged {
			return badRequest("Cannot modify the route key of a route managed by API Gateway")
		}

		if err := validateRouteKey(protocol, next.RouteKey); err != nil {
			return err
		}

		if err := checkRouteKeyFree(ad, next.RouteKey, cur.RouteID); err != nil {
			return err
		}
	}

	if err := validateAuthorizationType(protocol, next.AuthorizationType); err != nil {
		return err
	}

	if err := validateRouteAuthorizer(ad, next.AuthorizationType, next.AuthorizerID); err != nil {
		return err
	}

	if next.Target == cur.Target {
		return nil
	}

	return validateRouteTarget(ad, next.Target)
}

// copyRoute returns a deep copy of a Route.
func copyRoute(r *driver.Route) driver.Route {
	out := *r
	out.AuthorizationScopes = append([]string(nil), r.AuthorizationScopes...)
	out.RequestModels = copyStrMap(r.RequestModels)
	out.RequestParameters = copyParams(r.RequestParameters)

	return out
}

func copyParams(in map[string]driver.ParamConstraint) map[string]driver.ParamConstraint {
	if in == nil {
		return nil
	}

	out := make(map[string]driver.ParamConstraint, len(in))
	for k, v := range in {
		out[k] = v
	}

	return out
}
