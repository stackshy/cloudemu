// Package emr implements the Amazon EMR (Elastic MapReduce) AWS JSON 1.1
// protocol as a server.Handler. Point the real aws-sdk-go-v2/service/emr client
// (or the `aws emr` CLI) at a Server registered with this handler and the
// cluster/step lifecycle runs against an in-memory backend.
//
// EMR uses the AWS JSON 1.1 wire shape (POST + JSON body dispatched on the
// X-Amz-Target header, prefix "ElasticMapReduce."). The provider owns all state;
// the handler translates requests, responses, and errors.
package emr

import (
	"context"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

const targetPrefix = "ElasticMapReduce."

// Handler serves EMR JSON-RPC requests backed by an in-memory cluster store.
type Handler struct {
	store  driver.EMR
	routes map[string]http.HandlerFunc
}

// New returns a handler backed by the supplied EMR driver.
func New(d driver.EMR) *Handler {
	h := &Handler{store: d}
	h.routes = map[string]http.HandlerFunc{
		"RunJobFlow":                     h.runJobFlow,
		"DescribeCluster":                h.describeCluster,
		"ListClusters":                   h.listClusters,
		"TerminateJobFlows":              h.terminateJobFlows,
		"AddJobFlowSteps":                h.addJobFlowSteps,
		"ListSteps":                      h.listSteps,
		"DescribeStep":                   h.describeStep,
		"CancelSteps":                    h.cancelSteps,
		"AddInstanceGroups":              h.addInstanceGroups,
		"ModifyInstanceGroups":           h.modifyInstanceGroups,
		"ListInstanceGroups":             h.listInstanceGroups,
		"ListInstances":                  h.listInstances,
		"ListBootstrapActions":           h.listBootstrapActions,
		"SetTerminationProtection":       h.setTerminationProtection,
		"SetVisibleToAllUsers":           h.setVisibleToAllUsers,
		"SetKeepJobFlowAliveWhenNoSteps": h.setKeepJobFlowAliveWhenNoSteps,
		"SetUnhealthyNodeReplacement":    h.setUnhealthyNodeReplacement,
		"AddTags":                        h.addTagsHandler,
		"RemoveTags":                     h.removeTagsHandler,

		"GetAutoTerminationPolicy":    h.getAutoTerminationPolicy,
		"PutAutoTerminationPolicy":    h.putAutoTerminationPolicy,
		"RemoveAutoTerminationPolicy": h.removeAutoTerminationPolicy,

		"CreateSecurityConfiguration":   h.createSecurityConfiguration,
		"DescribeSecurityConfiguration": h.describeSecurityConfiguration,
		"DeleteSecurityConfiguration":   h.deleteSecurityConfiguration,
		"ListSecurityConfigurations":    h.listSecurityConfigurations,

		"ModifyCluster":       h.modifyCluster,
		"AddInstanceFleet":    h.addInstanceFleet,
		"ModifyInstanceFleet": h.modifyInstanceFleet,
		"ListInstanceFleets":  h.listInstanceFleets,

		"PutManagedScalingPolicy":    h.putManagedScalingPolicy,
		"GetManagedScalingPolicy":    h.getManagedScalingPolicy,
		"RemoveManagedScalingPolicy": h.removeManagedScalingPolicy,
		"PutAutoScalingPolicy":       h.putAutoScalingPolicy,
		"RemoveAutoScalingPolicy":    h.removeAutoScalingPolicy,

		"GetBlockPublicAccessConfiguration": h.getBlockPublicAccess,
		"PutBlockPublicAccessConfiguration": h.putBlockPublicAccess,
		"ListReleaseLabels":                 h.listReleaseLabels,
		"ListSupportedInstanceTypes":        h.listSupportedInstanceTypes,

		"CreateStudio":               h.createStudio,
		"DescribeStudio":             h.describeStudio,
		"UpdateStudio":               h.updateStudio,
		"DeleteStudio":               h.deleteStudio,
		"ListStudios":                h.listStudios,
		"CreateStudioSessionMapping": h.createStudioSessionMapping,
		"GetStudioSessionMapping":    h.getStudioSessionMapping,
		"UpdateStudioSessionMapping": h.updateStudioSessionMapping,
		"DeleteStudioSessionMapping": h.deleteStudioSessionMapping,
		"ListStudioSessionMappings":  h.listStudioSessionMappings,

		"StartNotebookExecution":    h.startNotebookExecution,
		"DescribeNotebookExecution": h.describeNotebookExecution,
		"StopNotebookExecution":     h.stopNotebookExecution,
		"ListNotebookExecutions":    h.listNotebookExecutions,
	}

	return h
}

// signingName is the SigV4 signing name of the service.
const signingName = "elasticmapreduce"

// Routes declares the X-Amz-Target prefix of the service's JSON protocol.
func (*Handler) Routes() []server.Route {
	return server.WithCodec(awsjson.RPC(errorTable()), []server.Route{{Service: signingName, Match: server.Match{TargetPrefix: targetPrefix}}})
}

// ServeHTTP dispatches EMR operations based on X-Amz-Target.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	op := strings.TrimPrefix(r.Header.Get("X-Amz-Target"), targetPrefix)

	if fn, ok := h.routes[op]; ok {
		fn(w, r)

		return
	}

	writeErr(w, cerrors.New(cerrors.Unimplemented, "unsupported EMR operation: "+r.Header.Get("X-Amz-Target")))
}

// dispatch decodes a JSON request of type Req, invokes call, and writes the
// returned value as JSON (or maps the error).
func dispatch[Req any](
	h *Handler, w http.ResponseWriter, r *http.Request,
	call func(*Handler, context.Context, *Req) (any, error),
) {
	var req Req
	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	out, err := call(h, r.Context(), &req)
	if err != nil {
		writeErr(w, err)

		return
	}

	wire.WriteJSON(w, out)
}

// IAMService returns the IAM service prefix of the operations this handler
// serves.
func (*Handler) IAMService() string { return signingName }
