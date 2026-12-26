package cloudformation

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	cfn "github.com/stackshy/cloudemu/v2/services/cloudformation/driver"
)

func (h *Handler) createStack(w http.ResponseWriter, r *http.Request) {
	in := createInput(r.Form)

	stack, err := h.api.CreateStack(r.Context(), &in)
	if err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, createStackResponse{
		Xmlns: Namespace, Result: stackIDResult{StackID: stack.ID}, Meta: meta(),
	})
}

func (h *Handler) updateStack(w http.ResponseWriter, r *http.Request) {
	in := updateInput(r.Form)

	stack, err := h.api.UpdateStack(r.Context(), &in)
	if err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, updateStackResponse{
		Xmlns: Namespace, Result: stackIDResult{StackID: stack.ID}, Meta: meta(),
	})
}

func (h *Handler) continueUpdateRollback(w http.ResponseWriter, r *http.Request) {
	err := h.api.ContinueUpdateRollback(r.Context(), &cfn.ContinueUpdateRollbackInput{
		StackName:          r.Form.Get("StackName"),
		ResourcesToSkip:    awsquery.ListStrings(r.Form, "ResourcesToSkip.member"),
		ClientRequestToken: r.Form.Get("ClientRequestToken"),
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, continueUpdateRollbackResponse{Xmlns: Namespace, Meta: meta()})
}

func (h *Handler) deleteStack(w http.ResponseWriter, r *http.Request) {
	in := &cfn.DeleteStackInput{
		StackName:          r.Form.Get("StackName"),
		RetainResources:    awsquery.ListStrings(r.Form, "RetainResources.member"),
		DeletionMode:       r.Form.Get("DeletionMode"),
		ClientRequestToken: r.Form.Get("ClientRequestToken"),
	}

	if err := h.api.DeleteStack(r.Context(), in); err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, deleteStackResponse{Xmlns: Namespace, Meta: meta()})
}

func (h *Handler) describeStacks(w http.ResponseWriter, r *http.Request) {
	stacks, err := h.api.DescribeStacks(r.Context(), r.Form.Get("StackName"))
	if err != nil {
		writeErr(w, err)
		return
	}

	var resp describeStacksResponse
	resp.Xmlns = Namespace
	resp.Meta = meta()

	for i := range stacks {
		resp.Result.Stacks = append(resp.Result.Stacks, toStackXML(&stacks[i]))
	}

	awsquery.WriteXMLResponse(w, resp)
}

func (h *Handler) describeStackEvents(w http.ResponseWriter, r *http.Request) {
	events, err := h.api.DescribeStackEvents(r.Context(), r.Form.Get("StackName"))
	if err != nil {
		writeErr(w, err)
		return
	}

	var resp describeStackEventsResponse
	resp.Xmlns = Namespace
	resp.Meta = meta()

	for i := range events {
		e := &events[i]
		resp.Result.StackEvents = append(resp.Result.StackEvents, eventXML{
			StackID: e.StackID, EventID: e.EventID, StackName: e.StackName,
			LogicalResourceID: e.LogicalID, PhysicalResourceID: e.PhysicalID,
			ResourceType: e.ResourceType, Timestamp: isoTime(e.Timestamp),
			ResourceStatus: e.Status, ResourceStatusReason: e.StatusReason,
			ClientRequestToken: e.ClientRequestToken,
		})
	}

	awsquery.WriteXMLResponse(w, resp)
}

func (h *Handler) listStacks(w http.ResponseWriter, r *http.Request) {
	summaries, err := h.api.ListStacks(r.Context(), awsquery.ListStrings(r.Form, "StackStatusFilter.member"))
	if err != nil {
		writeErr(w, err)
		return
	}

	var resp listStacksResponse
	resp.Xmlns = Namespace
	resp.Meta = meta()

	for i := range summaries {
		s := &summaries[i]
		resp.Result.StackSummaries = append(resp.Result.StackSummaries, summaryXML{
			StackID: s.ID, StackName: s.Name, TemplateDescription: s.TemplateDescription,
			CreationTime: isoTime(s.CreationTime), LastUpdatedTime: isoTime(s.LastUpdated),
			DeletionTime: isoTime(s.DeletionTime), StackStatus: s.Status, StackStatusReason: s.StatusReason,
		})
	}

	awsquery.WriteXMLResponse(w, resp)
}

func (h *Handler) describeStackResources(w http.ResponseWriter, r *http.Request) {
	name := r.Form.Get("StackName")

	resources, err := h.api.DescribeStackResources(r.Context(), name)
	if err != nil {
		writeErr(w, err)
		return
	}

	stackID, stackName := h.stackIdentity(r, name)

	var resp describeStackResourcesResponse
	resp.Xmlns = Namespace
	resp.Meta = meta()

	for _, res := range resources {
		resp.Result.StackResources = append(resp.Result.StackResources, resourceXML{
			StackID: stackID, StackName: stackName, LogicalResourceID: res.LogicalID,
			PhysicalResourceID: res.PhysicalID, ResourceType: res.Type,
			Timestamp: isoTime(res.Timestamp), ResourceStatus: res.Status,
			ResourceStatusReason: res.StatusReason,
		})
	}

	awsquery.WriteXMLResponse(w, resp)
}

func (h *Handler) listStackResources(w http.ResponseWriter, r *http.Request) {
	resources, err := h.api.ListStackResources(r.Context(), r.Form.Get("StackName"))
	if err != nil {
		writeErr(w, err)
		return
	}

	var resp listStackResourcesResponse
	resp.Xmlns = Namespace
	resp.Meta = meta()

	for _, res := range resources {
		resp.Result.StackResourceSummaries = append(resp.Result.StackResourceSummaries, resourceSummaryXML{
			LogicalResourceID: res.LogicalID, PhysicalResourceID: res.PhysicalID,
			ResourceType: res.Type, LastUpdatedTimestamp: isoTime(res.Timestamp),
			ResourceStatus: res.Status, ResourceStatusReason: res.StatusReason,
		})
	}

	awsquery.WriteXMLResponse(w, resp)
}

func (h *Handler) getTemplate(w http.ResponseWriter, r *http.Request) {
	body, err := h.api.GetTemplate(r.Context(), r.Form.Get("StackName"))
	if err != nil {
		writeErr(w, err)
		return
	}

	var resp getTemplateResponse
	resp.Xmlns = Namespace
	resp.Meta = meta()
	resp.Result.TemplateBody = body

	awsquery.WriteXMLResponse(w, resp)
}

// stackIdentity resolves a stack's id and name for stamping onto resource rows.
// The request may name the stack by either. A lookup failure degrades to the
// value given.
func (h *Handler) stackIdentity(r *http.Request, nameOrID string) (id, name string) {
	stacks, err := h.api.DescribeStacks(r.Context(), nameOrID)
	if err != nil || len(stacks) == 0 {
		return nameOrID, nameOrID
	}

	return stacks[0].ID, stacks[0].Name
}

func (h *Handler) getTemplateSummary(w http.ResponseWriter, r *http.Request) {
	sum, err := h.api.GetTemplateSummary(r.Context(), &cfn.GetTemplateSummaryInput{
		StackName:    r.Form.Get("StackName"),
		TemplateBody: r.Form.Get("TemplateBody"),
		TemplateURL:  r.Form.Get("TemplateURL"),
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	var resp getTemplateSummaryResponse
	resp.Xmlns = Namespace
	resp.Meta = meta()
	resp.Result.Description = sum.Description
	resp.Result.Capabilities = sum.Capabilities
	resp.Result.CapabilitiesReason = sum.CapabilitiesReason
	resp.Result.DeclaredTransforms = sum.DeclaredTransforms
	resp.Result.ResourceTypes = sum.ResourceTypes
	resp.Result.Version = sum.Version

	for _, p := range sum.Parameters {
		x := parameterDeclarationXML{ParameterKey: p.Key, ParameterType: p.Type, NoEcho: p.NoEcho, Description: p.Description}
		if p.HasDefault {
			x.DefaultValue = &p.DefaultValue
		}

		resp.Result.Parameters = append(resp.Result.Parameters, x)
	}

	awsquery.WriteXMLResponse(w, resp)
}

func (h *Handler) validateTemplate(w http.ResponseWriter, r *http.Request) {
	sum, err := h.api.ValidateTemplate(r.Context(), &cfn.ValidateTemplateInput{
		TemplateBody: r.Form.Get("TemplateBody"),
		TemplateURL:  r.Form.Get("TemplateURL"),
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	var resp validateTemplateResponse
	resp.Xmlns = Namespace
	resp.Meta = meta()
	resp.Result.Description = sum.Description
	resp.Result.Capabilities = sum.Capabilities
	resp.Result.CapabilitiesReason = sum.CapabilitiesReason
	resp.Result.DeclaredTransforms = sum.DeclaredTransforms

	for _, p := range sum.Parameters {
		x := templateParameterXML{ParameterKey: p.Key, NoEcho: p.NoEcho, Description: p.Description}
		if p.HasDefault {
			x.DefaultValue = &p.DefaultValue
		}

		resp.Result.Parameters = append(resp.Result.Parameters, x)
	}

	awsquery.WriteXMLResponse(w, resp)
}
