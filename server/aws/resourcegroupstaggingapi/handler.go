// Package resourcegroupstaggingapi serves the AWS Resource Groups Tagging
// API JSON 1.1 protocol against a *resourcediscovery.Engine. Real
// aws-sdk-go-v2/service/resourcegroupstaggingapi clients work end-to-end.
package resourcegroupstaggingapi

import (
	"fmt"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

const targetPrefix = "ResourceGroupsTaggingAPI_20170126."

// AWS service identifiers used to translate portable service names to the
// names that appear in real AWS ARN/filter syntax.
const (
	awsServiceEC2      = "ec2"
	awsServiceS3       = "s3"
	awsServiceDynamoDB = "dynamodb"
	awsServiceLambda   = "lambda"
)

// Error code returned for any tag-routing failure surfaced to the SDK
// client. Real AWS uses InvalidParameterException for both bad ARNs and
// resource-not-found.
const errInvalidParameter = "InvalidParameterException"

// tagPageSize is the internal page size for GetTagKeys/GetTagValues, which
// (unlike GetResources) carry no client-supplied page-size parameter.
const tagPageSize = 100

// Handler serves Resource Groups Tagging API JSON-RPC requests.
type Handler struct {
	engine *resourcediscovery.Engine
}

// New returns a handler backed by the given cross-service discovery engine.
func New(engine *resourcediscovery.Engine) *Handler {
	return &Handler{engine: engine}
}

// Matches returns true for an X-Amz-Target of "ResourceGroupsTaggingAPI_20170126.<Op>".
func (*Handler) Matches(r *http.Request) bool {
	return strings.HasPrefix(r.Header.Get("X-Amz-Target"), targetPrefix)
}

// Routes declares the X-Amz-Target prefix of the service's JSON protocol.
func (*Handler) Routes() []server.Route {
	return []server.Route{{Service: "tagging", Match: server.Match{TargetPrefix: targetPrefix}}}
}

// ServeHTTP dispatches by X-Amz-Target operation.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	op := strings.TrimPrefix(r.Header.Get("X-Amz-Target"), targetPrefix)

	switch op {
	case "GetResources":
		h.getResources(w, r)
	case "GetTagKeys":
		h.getTagKeys(w, r)
	case "GetTagValues":
		h.getTagValues(w, r)
	case "TagResources":
		h.tagResources(w, r)
	case "UntagResources":
		h.untagResources(w, r)
	default:
		awsjson.WriteError(w, http.StatusBadRequest,
			"UnknownOperationException", "unknown operation: "+op)
	}
}

type tagFilter struct {
	Key    string   `json:"Key"`
	Values []string `json:"Values"`
}

func (h *Handler) getResources(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ResourceTypeFilters []string    `json:"ResourceTypeFilters"`
		TagFilters          []tagFilter `json:"TagFilters"`
		ResourcesPerPage    int         `json:"ResourcesPerPage"`
		PaginationToken     string      `json:"PaginationToken"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	all, err := h.engine.ListAll(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}

	matched := make([]*resourcediscovery.Resource, 0, len(all))

	for i := range all {
		res := &all[i]
		if matchesTypeFilter(res, req.ResourceTypeFilters) && matchesTagFilters(res, req.TagFilters) {
			matched = append(matched, res)
		}
	}

	from, to, next := page(len(matched), req.PaginationToken, req.ResourcesPerPage)

	out := make([]map[string]any, 0, to-from)
	for _, res := range matched[from:to] {
		out = append(out, map[string]any{
			"ResourceARN": res.ARN,
			"Tags":        toTagList(res.Tags),
		})
	}

	wire.WriteJSON(w, map[string]any{
		"ResourceTagMappingList": out,
		"PaginationToken":        next,
	})
}

func (h *Handler) getTagKeys(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PaginationToken string `json:"PaginationToken"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	keys, err := h.engine.GetTagKeys(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}

	from, to, next := page(len(keys), req.PaginationToken, tagPageSize)

	wire.WriteJSON(w, map[string]any{
		"TagKeys":         keys[from:to],
		"PaginationToken": next,
	})
}

func (h *Handler) getTagValues(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Key             string `json:"Key"`
		PaginationToken string `json:"PaginationToken"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	if req.Key == "" {
		awsjson.WriteError(w, http.StatusBadRequest, "ValidationException", "Key is required")
		return
	}

	vals, err := h.engine.GetTagValues(r.Context(), req.Key)
	if err != nil {
		writeErr(w, err)
		return
	}

	from, to, next := page(len(vals), req.PaginationToken, tagPageSize)

	wire.WriteJSON(w, map[string]any{
		"TagValues":       vals[from:to],
		"PaginationToken": next,
	})
}

func (h *Handler) tagResources(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ResourceARNList []string          `json:"ResourceARNList"`
		Tags            map[string]string `json:"Tags"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	if !validARNList(w, req.ResourceARNList) {
		return
	}

	failed := map[string]map[string]string{}

	for _, arn := range req.ResourceARNList {
		if err := h.engine.TagResourceByARN(r.Context(), arn, req.Tags); err != nil {
			failed[arn] = failedResource(arn, err)
		}
	}

	wire.WriteJSON(w, map[string]any{
		"FailedResourcesMap": failed,
	})
}

func (h *Handler) untagResources(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ResourceARNList []string `json:"ResourceARNList"`
		TagKeys         []string `json:"TagKeys"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	if !validARNList(w, req.ResourceARNList) {
		return
	}

	failed := map[string]map[string]string{}

	for _, arn := range req.ResourceARNList {
		if err := h.engine.UntagResourceByARN(r.Context(), arn, req.TagKeys); err != nil {
			failed[arn] = failedResource(arn, err)
		}
	}

	wire.WriteJSON(w, map[string]any{
		"FailedResourcesMap": failed,
	})
}

// maxTagARNs is the most ARNs TagResources and UntagResources take in one call.
const maxTagARNs = 20

// validARNList applies the 1 to 20 bound AWS puts on ResourceARNList.
func validARNList(w http.ResponseWriter, arns []string) bool {
	switch {
	case len(arns) == 0:
		awsjson.WriteError(w, http.StatusBadRequest, "ValidationException",
			"1 validation error detected: ResourceARNList must have at least 1 element")
	case len(arns) > maxTagARNs:
		awsjson.WriteError(w, http.StatusBadRequest, "ValidationException",
			fmt.Sprintf("1 validation error detected: Value at 'resourceARNList' failed to satisfy "+
				"constraint: Member must have length less than or equal to %d", maxTagARNs))
	default:
		return true
	}

	return false
}

func matchesTypeFilter(r *resourcediscovery.Resource, filters []string) bool {
	if len(filters) == 0 {
		return true
	}

	// The AWS service token is authoritative when read from the resource's own
	// ARN (segment 3 of arn:aws:<service>:…), which every service populates. Fall
	// back to the portable→AWS name map only for rows whose identifier is not a
	// real ARN (e.g. a Route 53 hosted-zone id).
	awsService := awsServiceFromARN(r.ARN)
	if awsService == "" {
		awsService = portableToAWSService(r.Service)
	}

	// Filter syntax: "service" (e.g., "s3") or "service:type" (e.g., "dynamodb:table").
	for _, f := range filters {
		svc, rt, hasType := strings.Cut(f, ":")
		if !strings.EqualFold(svc, awsService) {
			continue
		}

		if !hasType {
			return true
		}

		if strings.EqualFold(rt, r.Type) {
			return true
		}
	}

	return false
}

// awsServiceFromARN returns the service token (segment 3) of an arn:aws:<service>:…
// ARN, or "" when the identifier is not an AWS ARN.
func awsServiceFromARN(arn string) string {
	const prefix = "arn:aws:"
	if !strings.HasPrefix(arn, prefix) {
		return ""
	}

	svc, _, ok := strings.Cut(arn[len(prefix):], ":")
	if !ok {
		return ""
	}

	return svc
}

func portableToAWSService(s string) string {
	switch s {
	case "compute", "networking":
		return awsServiceEC2
	case "storage":
		return awsServiceS3
	case "database":
		return awsServiceDynamoDB
	case "serverless":
		return awsServiceLambda
	default:
		return s
	}
}

func matchesTagFilters(r *resourcediscovery.Resource, filters []tagFilter) bool {
	for _, tf := range filters {
		got, ok := r.Tags[tf.Key]
		if !ok {
			return false
		}

		if len(tf.Values) == 0 {
			continue
		}

		matched := false

		for _, v := range tf.Values {
			if v == got {
				matched = true
				break
			}
		}

		if !matched {
			return false
		}
	}

	return true
}

func toTagList(tags map[string]string) []map[string]string {
	out := make([]map[string]string, 0, len(tags))
	for k, v := range tags {
		out = append(out, map[string]string{"Key": k, "Value": v})
	}

	return out
}

// failedResource renders a FailedResourcesMap entry without leaking internal
// cerrors phrasing. The ErrorMessage is a stable, AWS-plausible string keyed on
// the surfaced error code.
func failedResource(arn string, err error) map[string]string {
	code := awsErrorCode(err)

	msg := "An internal error occurred while processing the resource"
	if code == errInvalidParameter {
		msg = "The specified resource ARN is not valid or the resource was not found: " + arn
	}

	return map[string]string{"ErrorCode": code, "ErrorMessage": msg}
}

func awsErrorCode(err error) string {
	switch {
	case cerrors.IsNotFound(err), cerrors.IsInvalidArgument(err):
		return errInvalidParameter
	default:
		return "InternalServiceException"
	}
}

func writeErr(w http.ResponseWriter, err error) {
	switch {
	case cerrors.IsNotFound(err), cerrors.IsInvalidArgument(err):
		awsjson.WriteError(w, http.StatusBadRequest, errInvalidParameter, err.Error())
	default:
		awsjson.WriteError(w, http.StatusInternalServerError, "InternalServiceException", err.Error())
	}
}

// IAMService returns the IAM service prefix of the operations this handler
// serves.
func (*Handler) IAMService() string { return "tag" }
