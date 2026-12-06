package aoss

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/aoss/driver"
)

// registerVpcEndpointRoutes wires the VPC endpoint operations.
func (h *Handler) registerVpcEndpointRoutes() {
	h.routes["CreateVpcEndpoint"] = h.createVpcEndpoint
	h.routes["BatchGetVpcEndpoint"] = h.batchGetVpcEndpoint
	h.routes["ListVpcEndpoints"] = h.listVpcEndpoints
	h.routes["UpdateVpcEndpoint"] = h.updateVpcEndpoint
	h.routes["DeleteVpcEndpoint"] = h.deleteVpcEndpoint
}

type vpcEndpointDetailJSON struct {
	CreatedDate      int64    `json:"createdDate"`
	FailureCode      string   `json:"failureCode,omitempty"`
	FailureMessage   string   `json:"failureMessage,omitempty"`
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	SecurityGroupIDs []string `json:"securityGroupIds,omitempty"`
	Status           string   `json:"status"`
	SubnetIDs        []string `json:"subnetIds"`
	VpcID            string   `json:"vpcId"`
}

func toVpcEndpointDetail(e *driver.VpcEndpoint) vpcEndpointDetailJSON {
	return vpcEndpointDetailJSON{
		CreatedDate: epochMillis(e.CreatedDate), FailureCode: e.FailureCode, FailureMessage: e.FailureMessage,
		ID: e.ID, Name: e.Name, SecurityGroupIDs: e.SecurityGroupIDs, Status: e.Status,
		SubnetIDs: e.SubnetIDs, VpcID: e.VpcID,
	}
}

type vpcEndpointBriefJSON struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

type createVpcEndpointRequest struct {
	ClientToken      string   `json:"clientToken"`
	Name             string   `json:"name"`
	SecurityGroupIDs []string `json:"securityGroupIds"`
	SubnetIDs        []string `json:"subnetIds"`
	VpcID            string   `json:"vpcId"`
}

func (h *Handler) createVpcEndpoint(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *createVpcEndpointRequest) (any, error) {
		ep, err := h.aoss.CreateVpcEndpoint(ctx, &driver.CreateVpcEndpointInput{
			Name: req.Name, VpcID: req.VpcID, SubnetIDs: req.SubnetIDs, SecurityGroupIDs: req.SecurityGroupIDs,
		})
		if err != nil {
			return nil, err
		}

		return struct {
			Detail vpcEndpointBriefJSON `json:"createVpcEndpointDetail"`
		}{vpcEndpointBriefJSON{ID: ep.ID, Name: ep.Name, Status: ep.Status}}, nil
	})
}

type batchGetVpcEndpointRequest struct {
	IDs []string `json:"ids"`
}

type vpcEndpointErrorJSON struct {
	ErrorCode    string `json:"errorCode,omitempty"`
	ErrorMessage string `json:"errorMessage,omitempty"`
	ID           string `json:"id,omitempty"`
}

type batchGetVpcEndpointResponse struct {
	Details []vpcEndpointDetailJSON `json:"vpcEndpointDetails"`
	Errors  []vpcEndpointErrorJSON  `json:"vpcEndpointErrorDetails"`
}

func (h *Handler) batchGetVpcEndpoint(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *batchGetVpcEndpointRequest) (any, error) {
		details, errs, err := h.aoss.BatchGetVpcEndpoint(ctx, req.IDs)
		if err != nil {
			return nil, err
		}

		resp := batchGetVpcEndpointResponse{
			Details: make([]vpcEndpointDetailJSON, 0, len(details)),
			Errors:  make([]vpcEndpointErrorJSON, 0, len(errs)),
		}

		for i := range details {
			resp.Details = append(resp.Details, toVpcEndpointDetail(&details[i]))
		}

		for _, e := range errs {
			resp.Errors = append(resp.Errors, vpcEndpointErrorJSON{ErrorCode: e.ErrorCode, ErrorMessage: e.ErrorMessage, ID: e.ID})
		}

		return resp, nil
	})
}

type listVpcEndpointsRequest struct {
	MaxResults         int32  `json:"maxResults"`
	NextToken          string `json:"nextToken"`
	VpcEndpointFilters struct {
		Status string `json:"status"`
	} `json:"vpcEndpointFilters"`
}

func (h *Handler) listVpcEndpoints(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *listVpcEndpointsRequest) (any, error) {
		eps, next, err := h.aoss.ListVpcEndpoints(ctx, req.VpcEndpointFilters.Status,
			driver.Page{NextToken: req.NextToken, MaxResults: req.MaxResults})
		if err != nil {
			return nil, err
		}

		summaries := make([]vpcEndpointBriefJSON, 0, len(eps))
		for i := range eps {
			summaries = append(summaries, vpcEndpointBriefJSON{ID: eps[i].ID, Name: eps[i].Name, Status: eps[i].Status})
		}

		return struct {
			NextToken string                 `json:"nextToken,omitempty"`
			Summaries []vpcEndpointBriefJSON `json:"vpcEndpointSummaries"`
		}{next, summaries}, nil
	})
}

type updateVpcEndpointRequest struct {
	AddSecurityGroupIDs    []string `json:"addSecurityGroupIds"`
	AddSubnetIDs           []string `json:"addSubnetIds"`
	ClientToken            string   `json:"clientToken"`
	ID                     string   `json:"id"`
	RemoveSecurityGroupIDs []string `json:"removeSecurityGroupIds"`
	RemoveSubnetIDs        []string `json:"removeSubnetIds"`
}

type updateVpcEndpointDetailJSON struct {
	ID               string   `json:"id"`
	LastModifiedDate int64    `json:"lastModifiedDate"`
	Name             string   `json:"name"`
	SecurityGroupIDs []string `json:"securityGroupIds"`
	Status           string   `json:"status"`
	SubnetIDs        []string `json:"subnetIds"`
}

func (h *Handler) updateVpcEndpoint(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *updateVpcEndpointRequest) (any, error) {
		ep, err := h.aoss.UpdateVpcEndpoint(ctx, &driver.UpdateVpcEndpointInput{
			ID: req.ID, AddSubnetIDs: req.AddSubnetIDs, RemoveSubnetIDs: req.RemoveSubnetIDs,
			AddSecurityGroupIDs: req.AddSecurityGroupIDs, RemoveSecurityGroupIDs: req.RemoveSecurityGroupIDs,
		})
		if err != nil {
			return nil, err
		}

		// The documented response member is capitalised: "UpdateVpcEndpointDetail".
		return struct {
			Detail updateVpcEndpointDetailJSON `json:"UpdateVpcEndpointDetail"`
		}{updateVpcEndpointDetailJSON{
			ID: ep.ID, LastModifiedDate: epochMillis(ep.LastModifiedDate), Name: ep.Name,
			SecurityGroupIDs: nonNil(ep.SecurityGroupIDs), Status: ep.Status, SubnetIDs: nonNil(ep.SubnetIDs),
		}}, nil
	})
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}

	return s
}

type deleteVpcEndpointRequest struct {
	ClientToken string `json:"clientToken"`
	ID          string `json:"id"`
}

func (h *Handler) deleteVpcEndpoint(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *deleteVpcEndpointRequest) (any, error) {
		ep, err := h.aoss.DeleteVpcEndpoint(ctx, req.ID)
		if err != nil {
			return nil, err
		}

		return struct {
			Detail vpcEndpointBriefJSON `json:"deleteVpcEndpointDetail"`
		}{vpcEndpointBriefJSON{ID: ep.ID, Name: ep.Name, Status: ep.Status}}, nil
	})
}
