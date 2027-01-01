package ecs

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/services/ecs/driver"
)

func (h *Handler) routeTaskDefs(w http.ResponseWriter, r *http.Request, op string) bool {
	switch op {
	case "RegisterTaskDefinition":
		h.registerTaskDefinition(w, r)
	case "ListTaskDefinitions":
		h.listTaskDefinitions(w, r)
	case "DescribeTaskDefinition":
		h.describeTaskDefinition(w, r)
	case "DeregisterTaskDefinition":
		h.deregisterTaskDefinition(w, r)
	case "ListTaskDefinitionFamilies":
		h.listTaskDefinitionFamilies(w, r)
	default:
		return false
	}

	return true
}

func (h *Handler) listTaskDefinitionFamilies(w http.ResponseWriter, r *http.Request) {
	var req struct {
		FamilyPrefix string `json:"familyPrefix"`
		Status       string `json:"status"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	families, err := h.ecs.ListTaskDefinitionFamilies(r.Context(), req.FamilyPrefix, req.Status)
	if err != nil {
		writeErr(w, err)

		return
	}

	wire.WriteJSON(w, map[string]any{"families": families})
}

func (h *Handler) registerTaskDefinition(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Family                  string                     `json:"family"`
		ContainerDefinitions    []wireContainerDef         `json:"containerDefinitions"`
		CPU                     string                     `json:"cpu"`
		Memory                  string                     `json:"memory"`
		NetworkMode             string                     `json:"networkMode"`
		RequiresCompatibilities []string                   `json:"requiresCompatibilities"`
		TaskRoleArn             string                     `json:"taskRoleArn"`
		ExecutionRoleArn        string                     `json:"executionRoleArn"`
		Volumes                 []wireVolume               `json:"volumes"`
		EphemeralStorage        *wireEphemeralStorage      `json:"ephemeralStorage"`
		PidMode                 string                     `json:"pidMode"`
		IpcMode                 string                     `json:"ipcMode"`
		RuntimePlatform         *wireRuntimePlatform       `json:"runtimePlatform"`
		ProxyConfiguration      *wireProxyConfiguration    `json:"proxyConfiguration"`
		PlacementConstraints    []wirePlacementConstraint  `json:"placementConstraints"`
		InferenceAccelerators   []wireInferenceAccelerator `json:"inferenceAccelerators"`
		EnableFaultInjection    bool                       `json:"enableFaultInjection"`
		Tags                    []wireTag                  `json:"tags"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	td, err := h.ecs.RegisterTaskDefinition(r.Context(), driver.RegisterTaskDefinitionInput{
		Family:                  req.Family,
		ContainerDefinitions:    toContainerDefs(req.ContainerDefinitions),
		CPU:                     req.CPU,
		Memory:                  req.Memory,
		NetworkMode:             req.NetworkMode,
		RequiresCompatibilities: req.RequiresCompatibilities,
		TaskRoleARN:             req.TaskRoleArn,
		ExecutionRoleARN:        req.ExecutionRoleArn,
		Volumes:                 toVolumes(req.Volumes),
		EphemeralStorage:        toEphemeralStorage(req.EphemeralStorage),
		PidMode:                 req.PidMode,
		IpcMode:                 req.IpcMode,
		RuntimePlatform:         toRuntimePlatform(req.RuntimePlatform),
		ProxyConfiguration:      toProxyConfiguration(req.ProxyConfiguration),
		PlacementConstraints:    toPlacementConstraints(req.PlacementConstraints),
		InferenceAccelerators:   toInferenceAccelerators(req.InferenceAccelerators),
		EnableFaultInjection:    req.EnableFaultInjection,
		Tags:                    toTags(req.Tags),
	})
	if err != nil {
		writeErr(w, err)

		return
	}

	wire.WriteJSON(w, map[string]any{"taskDefinition": taskDefToWire(td), "tags": fromTags(td.Tags)})
}

// taskDefPosition orders task definition ARNs by family, then by the number of
// the revision.
func taskDefPosition(arn string) []string {
	i := strings.LastIndexByte(arn, ':')
	revision, _ := strconv.ParseInt(arn[i+1:], 10, 64)

	return []string{arn[:max(i, 0)], pagination.IntPosition(revision)}
}

func (h *Handler) listTaskDefinitions(w http.ResponseWriter, r *http.Request) {
	var req struct {
		FamilyPrefix string `json:"familyPrefix"`
		Status       string `json:"status"`
		Sort         string `json:"sort"`
		MaxResults   int    `json:"maxResults"`
		NextToken    string `json:"nextToken"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	defs, err := h.ecs.ListTaskDefinitions(r.Context(), req.FamilyPrefix, req.Status, req.Sort)
	if err != nil {
		writeErr(w, err)

		return
	}

	arns := make([]string, 0, len(defs))
	for i := range defs {
		arns = append(arns, defs[i].ARN)
	}

	order := pagination.Ascending
	if strings.EqualFold(req.Sort, "DESC") {
		order = pagination.Descending
	}

	items, next, ok := paginateBy(w, arns, taskDefPosition, order, req.MaxResults, req.NextToken)
	if !ok {
		return
	}

	wire.WriteJSON(w, listResponse("taskDefinitionArns", items, next))
}

func (h *Handler) describeTaskDefinition(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TaskDefinition string   `json:"taskDefinition"`
		Include        []string `json:"include"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	td, err := h.ecs.DescribeTaskDefinition(r.Context(), req.TaskDefinition)
	if err != nil {
		writeErr(w, err)

		return
	}

	resp := map[string]any{"taskDefinition": taskDefToWire(td)}

	// Tags are only returned when the caller opts in via include=TAGS.
	if includes(req.Include, "TAGS") {
		resp["tags"] = fromTags(td.Tags)
	}

	wire.WriteJSON(w, resp)
}

func (h *Handler) deregisterTaskDefinition(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TaskDefinition string `json:"taskDefinition"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	td, err := h.ecs.DeregisterTaskDefinition(r.Context(), req.TaskDefinition)
	if err != nil {
		writeErr(w, err)

		return
	}

	wire.WriteJSON(w, map[string]any{"taskDefinition": taskDefToWire(td)})
}
