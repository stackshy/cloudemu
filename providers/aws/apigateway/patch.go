package apigateway

import (
	"context"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/apigateway/driver"
)

// opReplace, opAdd and opRemove are the JSON Patch ops API Gateway's
// patchOperations documents use.
const (
	opReplace = "replace"
	opAdd     = "add"
	opRemove  = "remove"
)

// pathContentHandling is the contentHandling patch path shared by
// integrations and integration responses.
const pathContentHandling = "/contentHandling"

// pathDescription is the JSON Pointer for the /description field, shared by the
// RestApi, Stage and Deployment patch appliers.
const pathDescription = "/description"

// UpdateRestAPI applies a patchOperations document to a REST API.
func (m *Mock) UpdateRestAPI(_ context.Context, id string, ops []driver.PatchOperation) (*driver.RestAPI, error) {
	ad, err := m.getAPI(id)
	if err != nil {
		return nil, err
	}

	var result *driver.RestAPI

	err = m.editAPI(ad, func(ad *apiData) error {
		for _, op := range ops {
			applyRestAPIPatch(&ad.api, op)
		}

		out := copyAPI(&ad.api)

		result = &out

		return nil
	})

	return result, err
}

// applyRestAPIPatch applies one patch op to a RestAPI, ignoring paths the model
// does not track (matching how a client only patches fields it manages).
func applyRestAPIPatch(api *driver.RestAPI, op driver.PatchOperation) {
	switch op.Path {
	case pathName:
		api.Name = op.Value
	case pathDescription:
		api.Description = op.Value
	case "/apiKeySource":
		api.APIKeySource = op.Value
	case "/policy":
		api.Policy = op.Value
	case "/disableExecuteApiEndpoint":
		api.DisableExecuteAPIEndpoint = parseBool(op.Value)
	case "/minimumCompressionSize":
		api.MinimumCompressionSize = parseCompressionSize(op)
	default:
		applyRestAPIListPatch(api, op)
	}
}

// applyRestAPIListPatch handles the slice-valued RestAPI patch paths
// (binaryMediaTypes add/remove and endpointConfiguration/types/<i> replace).
func applyRestAPIListPatch(api *driver.RestAPI, op driver.PatchOperation) {
	switch {
	case strings.HasPrefix(op.Path, "/binaryMediaTypes/"):
		mediaType := unescapePointer(strings.TrimPrefix(op.Path, "/binaryMediaTypes/"))
		api.BinaryMediaTypes = patchStringSlice(api.BinaryMediaTypes, op.Op, mediaType)
	case strings.HasPrefix(op.Path, "/endpointConfiguration/types/"):
		if op.Op == opReplace {
			idx, err := strconv.Atoi(strings.TrimPrefix(op.Path, "/endpointConfiguration/types/"))
			if err == nil && idx >= 0 && idx < len(api.EndpointConfigurationTypes) {
				api.EndpointConfigurationTypes[idx] = op.Value
			}
		}
	}
}

// parseCompressionSize maps a /minimumCompressionSize op to the stored pointer:
// remove (or a negative sentinel) disables compression (nil); a non-negative
// value enables it.
func parseCompressionSize(op driver.PatchOperation) *int {
	if op.Op == opRemove {
		return nil
	}

	n, err := strconv.Atoi(op.Value)
	if err != nil || n < 0 {
		return nil
	}

	return &n
}

// UpdateResource applies a patch document to a resource: /pathPart renames it
// and /parentId moves it, in both cases recomputing the affected subtree paths.
func (m *Mock) UpdateResource(
	_ context.Context, restAPIID, resourceID string, ops []driver.PatchOperation,
) (*driver.Resource, error) {
	ad, err := m.getAPI(restAPIID)
	if err != nil {
		return nil, err
	}

	var result *driver.Resource

	err = m.editAPI(ad, func(ad *apiData) error {
		res, ok := ad.resources[resourceID]
		if !ok {
			return cerrors.New(cerrors.NotFound, msgResourceNotFound)
		}

		for _, op := range ops {
			switch op.Path {
			case "/pathPart":
				res.PathPart = op.Value
			case "/parentId":
				if op.Value == resourceID {
					return cerrors.New(cerrors.InvalidArgument, "A resource cannot be its own parent")
				}

				if _, ok := ad.resources[op.Value]; !ok {
					return cerrors.New(cerrors.NotFound, msgResourceNotFound)
				}

				// Reject a move into the resource's own subtree: the target must not
				// be a descendant, or the tree would become cyclic and path
				// recomputation would never terminate. Check before mutating.
				for _, id := range descendants(ad.resources, resourceID) {
					if id == op.Value {
						return cerrors.New(cerrors.InvalidArgument, "Cannot move a resource into its own subtree")
					}
				}

				res.ParentID = op.Value
			}
		}

		recomputePaths(ad.resources, resourceID)

		out := copyResource(res)

		result = &out

		return nil
	})

	return result, err
}

// recomputePaths rebuilds the Path of resourceID and every descendant from the
// current parent chain, after a rename or move.
func recomputePaths(resources map[string]*driver.Resource, resourceID string) {
	for _, id := range descendants(resources, resourceID) {
		r := resources[id]
		if r.ParentID == "" {
			continue
		}

		if parent, ok := resources[r.ParentID]; ok {
			r.Path = joinPath(parent.Path, r.PathPart)
		}
	}
}

// UpdateMethod applies a patch document to a method.
func (m *Mock) UpdateMethod(
	_ context.Context, restAPIID, resourceID, httpMethod string, ops []driver.PatchOperation,
) (*driver.Method, error) {
	ad, err := m.getAPI(restAPIID)
	if err != nil {
		return nil, err
	}

	var result *driver.Method

	editErr := m.editAPI(ad, func(ad *apiData) error {
		res, ok := ad.resources[resourceID]
		if !ok {
			return cerrors.New(cerrors.NotFound, msgResourceNotFound)
		}

		mth, ok := res.Methods[normalizeMethod(httpMethod)]
		if !ok {
			return cerrors.New(cerrors.NotFound, msgMethodNotFound)
		}

		next := copyMethod(mth)
		for _, op := range ops {
			applyMethodPatch(&next, op)
		}

		if err := validateMethodRequestParams(next.RequestParameters); err != nil {
			return err
		}

		if !validAuthorizationType(next.AuthorizationType) {
			return cerrors.New(cerrors.InvalidArgument, msgAuthorizationType)
		}

		// The patched method must reference what PutMethod requires to exist.
		refs := &driver.PutMethodInput{
			AuthorizerID: next.AuthorizerID, RequestValidatorID: next.RequestValidatorID, RequestModels: next.RequestModels,
		}
		if err := checkMethodRefs(ad, next.AuthorizationType, refs); err != nil {
			return err
		}

		*mth = next
		out := copyMethod(mth)

		result = &out

		return nil
	})

	return result, editErr
}

// UpdateIntegration applies a patch document to a method's integration.
func (m *Mock) UpdateIntegration(
	_ context.Context, restAPIID, resourceID, httpMethod string, ops []driver.PatchOperation,
) (*driver.Integration, error) {
	ad, err := m.getAPI(restAPIID)
	if err != nil {
		return nil, err
	}

	// checkConnection reads the region's VPC links.
	m.regionMu.RLock()
	defer m.regionMu.RUnlock()

	var result *driver.Integration

	editErr := m.editAPI(ad, func(ad *apiData) error {
		res, ok := ad.resources[resourceID]
		if !ok {
			return cerrors.New(cerrors.NotFound, msgResourceNotFound)
		}

		mth, ok := res.Methods[normalizeMethod(httpMethod)]
		if !ok || mth.Integration == nil {
			return cerrors.New(cerrors.NotFound, msgIntegrationNotFound)
		}

		next := copyIntegration(mth.Integration)
		for _, op := range ops {
			if err := applyIntegrationPatch(&next, op); err != nil {
				return err
			}
		}

		// The patched integration must pass the rules PutIntegration applies.
		if err := validateIntegrationTarget(next.Type, next.IntegrationHTTPMethod, next.URI); err != nil {
			return err
		}

		if err := m.checkConnection(&next); err != nil {
			return err
		}

		if err := validateIntegrationSettings(&next, mth.RequestParameters); err != nil {
			return err
		}

		*mth.Integration = next
		out := copyIntegration(mth.Integration)

		result = &out

		return nil
	})

	return result, editErr
}

func applyIntegrationPatch(ig *driver.Integration, op driver.PatchOperation) error {
	if field := integrationValueField(ig, op.Path); field != nil {
		*field = op.Value

		return nil
	}

	switch op.Path {
	case "/timeoutInMillis":
		n, err := strconv.Atoi(op.Value)
		if err != nil {
			return cerrors.New(cerrors.InvalidArgument, msgIntegrationTimeout)
		}

		ig.TimeoutInMillis = n
	case "/credentials":
		ig.Credentials = patchRef(op)
	case pathContentHandling:
		ig.ContentHandling = patchRef(op)
	case "/cacheNamespace":
		ig.CacheNamespace = patchRef(op)
	default:
		if !applyConnectionPatch(ig, op) {
			applyIntegrationMapPatch(ig, op)
		}
	}

	return nil
}

// integrationValueField returns the integration string member a replace op sets
// to its value verbatim, or nil for any other path.
func integrationValueField(ig *driver.Integration, path string) *string {
	switch path {
	case "/uri":
		return &ig.URI
	case pathType:
		return &ig.Type
	case "/httpMethod", "/integrationHttpMethod":
		return &ig.IntegrationHTTPMethod
	case "/passthroughBehavior":
		return &ig.PassthroughBehavior
	default:
		return nil
	}
}

// applyConnectionPatch handles /connectionType and /connectionId, reporting
// whether the path was one of them.
func applyConnectionPatch(ig *driver.Integration, op driver.PatchOperation) bool {
	switch op.Path {
	case "/connectionType":
		ig.ConnectionType = orDefault(op.Value, connectionInternet)
	case "/connectionId":
		ig.ConnectionID = patchRef(op)
	default:
		return false
	}

	return true
}

// applyIntegrationMapPatch handles the map- and list-valued integration paths.
func applyIntegrationMapPatch(ig *driver.Integration, op driver.PatchOperation) {
	applyMapPatch(op, "/requestTemplates/", func(k, v string, remove bool) {
		ig.RequestTemplates = patchStrMap(ig.RequestTemplates, k, v, remove)
	})
	applyMapPatch(op, "/requestParameters/", func(k, v string, remove bool) {
		ig.RequestParameters = patchStrMap(ig.RequestParameters, k, v, remove)
	})
	applyMapPatch(op, "/cacheKeyParameters/", func(k, _ string, remove bool) {
		action := opAdd
		if remove {
			action = opRemove
		}

		ig.CacheKeyParameters = patchStringSlice(ig.CacheKeyParameters, action, k)
	})
}

// applyMethodPatch applies one patch op to a Method.
func applyMethodPatch(mth *driver.Method, op driver.PatchOperation) {
	switch op.Path {
	case "/authorizationType":
		mth.AuthorizationType = op.Value
	case "/apiKeyRequired":
		mth.APIKeyRequired = parseBool(op.Value)
	case "/operationName":
		mth.OperationName = patchRef(op)
	case "/authorizerId":
		mth.AuthorizerID = patchRef(op)
	case "/requestValidatorId":
		mth.RequestValidatorID = patchRef(op)
	case "/authorizationScopes":
		mth.AuthorizationScopes = patchStringSlice(mth.AuthorizationScopes, op.Op, op.Value)
	default:
		applyMapPatch(op, "/requestParameters/", func(k, v string, remove bool) {
			mth.RequestParameters = patchBoolMap(mth.RequestParameters, k, v, remove)
		})
		applyMapPatch(op, "/requestModels/", func(k, v string, remove bool) {
			mth.RequestModels = patchStrMap(mth.RequestModels, k, v, remove)
		})
	}
}

// UpdateDeployment applies a patch document to a deployment (only /description
// is mutable).
func (m *Mock) UpdateDeployment(
	_ context.Context, restAPIID, deploymentID string, ops []driver.PatchOperation,
) (*driver.Deployment, error) {
	ad, err := m.getAPI(restAPIID)
	if err != nil {
		return nil, err
	}

	var result *driver.Deployment

	err = m.editAPI(ad, func(ad *apiData) error {
		dep, ok := ad.deployments[deploymentID]
		if !ok {
			return cerrors.New(cerrors.NotFound, msgDeploymentNotFound)
		}

		for _, op := range ops {
			if op.Path == pathDescription {
				dep.Description = op.Value
			}
		}

		out := *dep

		result = &out

		return nil
	})

	return result, err
}

// UpdateStage applies a patch document to a stage.
func (m *Mock) UpdateStage(
	_ context.Context, restAPIID, stageName string, ops []driver.PatchOperation,
) (*driver.Stage, error) {
	ad, err := m.getAPI(restAPIID)
	if err != nil {
		return nil, err
	}

	// regionMu first (the documented lock order), so a certificate cannot be
	// deleted between the existence check and the attach.
	m.regionMu.RLock()
	defer m.regionMu.RUnlock()

	var result *driver.Stage

	editErr := m.editAPI(ad, func(ad *apiData) error {
		st, ok := ad.stages[stageName]
		if !ok {
			return cerrors.Newf(cerrors.NotFound, "Invalid stage identifier specified %s", stageName)
		}

		// Patch a copy so a failing op leaves the stage untouched.
		next := copyStage(st)
		for _, op := range ops {
			if err := m.applyStagePatch(ad, &next, op); err != nil {
				return err
			}
		}

		if len(next.Variables) > maxStageVariables {
			return cerrors.New(cerrors.InvalidArgument, msgStageVariableLimits)
		}

		if err := validateStageLogging(&next, m.account.CloudWatchRoleARN != ""); err != nil {
			return err
		}

		*st = next
		out := copyStage(st)

		result = &out

		return nil
	})

	return result, editErr
}

// applyStagePatch applies one patch op to a Stage, validating a /deploymentId,
// /clientCertificateId or /documentationVersion reference. The caller holds
// regionMu.
func (m *Mock) applyStagePatch(ad *apiData, st *driver.Stage, op driver.PatchOperation) error {
	switch {
	case op.Path == pathDescription:
		st.Description = op.Value
	case op.Path == "/deploymentId":
		if _, ok := ad.deployments[op.Value]; !ok {
			return cerrors.New(cerrors.NotFound, msgDeploymentNotFound)
		}

		st.DeploymentID = op.Value
	case op.Path == pathClientCertificateID || op.Path == pathDocumentationVersion:
		return m.applyStageRefPatch(ad, st, op)
	case strings.HasPrefix(op.Path, "/variables/"):
		key := unescapePointer(strings.TrimPrefix(op.Path, "/variables/"))
		if op.Op == opRemove {
			delete(st.Variables, key)

			return nil
		}

		if err := validateStageVariable(key, op.Value); err != nil {
			return err
		}

		if st.Variables == nil {
			st.Variables = map[string]string{}
		}

		st.Variables[key] = op.Value
	default:
		_, err := applyStageSettingsPatch(st, op)

		return err
	}

	return nil
}

// Stage patch paths that reference other resources.
const (
	pathClientCertificateID  = "/clientCertificateId"
	pathDocumentationVersion = "/documentationVersion"
)

// applyStageRefPatch sets or clears the stage's client certificate or
// documentation version, which must exist. The caller holds regionMu.
func (m *Mock) applyStageRefPatch(ad *apiData, st *driver.Stage, op driver.PatchOperation) error {
	ref := patchRef(op)

	if op.Path == pathClientCertificateID {
		if _, ok := m.certs[ref]; ref != "" && !ok {
			return cerrors.New(cerrors.NotFound, msgCertNotFound)
		}

		st.ClientCertificateID = ref

		return nil
	}

	if _, ok := ad.docVersions[ref]; ref != "" && !ok {
		return cerrors.New(cerrors.NotFound, msgDocVersionNotFound)
	}

	st.DocumentationVersion = ref

	return nil
}

// patchRef is the reference id a replace/add op sets; a remove op clears it.
func patchRef(op driver.PatchOperation) string {
	if op.Op == opRemove {
		return ""
	}

	return op.Value
}

// patchStringSlice adds or removes v from a string slice (used for the
// add/remove-valued list paths such as binaryMediaTypes).
func patchStringSlice(s []string, op, v string) []string {
	switch op {
	case opAdd, opReplace:
		for _, e := range s {
			if e == v {
				return s
			}
		}

		return append(s, v)
	case opRemove:
		out := s[:0:0]

		for _, e := range s {
			if e != v {
				out = append(out, e)
			}
		}

		return out
	default:
		return s
	}
}

// parseBool reports whether an on-the-wire patch value (always a string) is
// true.
func parseBool(v string) bool {
	b, _ := strconv.ParseBool(v)

	return b
}

// unescapePointer decodes a single JSON Pointer reference token ("~1" -> "/",
// "~0" -> "~"), so a map key or media type carrying those characters round-trips.
func unescapePointer(tok string) string {
	tok = strings.ReplaceAll(tok, "~1", "/")
	tok = strings.ReplaceAll(tok, "~0", "~")

	return tok
}
