package transfer

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/transfer/driver"
)

type describedAccessJSON struct {
	ExternalID            string                `json:"ExternalId"`
	Role                  string                `json:"Role,omitempty"`
	HomeDirectory         string                `json:"HomeDirectory,omitempty"`
	HomeDirectoryType     string                `json:"HomeDirectoryType,omitempty"`
	HomeDirectoryMappings []homeDirMapEntryJSON `json:"HomeDirectoryMappings,omitempty"`
	Policy                string                `json:"Policy,omitempty"`
	PosixProfile          *posixProfileJSON     `json:"PosixProfile,omitempty"`
}

type listedAccessJSON struct {
	ExternalID        string `json:"ExternalId"`
	HomeDirectory     string `json:"HomeDirectory,omitempty"`
	HomeDirectoryType string `json:"HomeDirectoryType,omitempty"`
	Role              string `json:"Role,omitempty"`
}

type createAccessRequest struct {
	ServerID              string                `json:"ServerId"`
	ExternalID            string                `json:"ExternalId"`
	Role                  string                `json:"Role"`
	HomeDirectory         string                `json:"HomeDirectory"`
	HomeDirectoryType     string                `json:"HomeDirectoryType"`
	HomeDirectoryMappings []homeDirMapEntryJSON `json:"HomeDirectoryMappings"`
	Policy                string                `json:"Policy"`
	PosixProfile          *posixProfileJSON     `json:"PosixProfile"`
}

type accessKeyResponse struct {
	ServerID   string `json:"ServerId"`
	ExternalID string `json:"ExternalId"`
}

func (h *Handler) createAccess(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *createAccessRequest) (any, error) {
		a := driver.Access{
			ServerID:              req.ServerID,
			ExternalID:            req.ExternalID,
			Role:                  req.Role,
			HomeDirectory:         req.HomeDirectory,
			HomeDirectoryType:     req.HomeDirectoryType,
			HomeDirectoryMappings: homeDirMappingsFromWire(req.HomeDirectoryMappings),
			Policy:                req.Policy,
			PosixProfile:          posixProfileFromWire(req.PosixProfile),
		}
		if err := h.transfer.CreateAccess(ctx, a); err != nil {
			return nil, err
		}

		return accessKeyResponse{ServerID: req.ServerID, ExternalID: req.ExternalID}, nil
	})
}

type describeAccessRequest struct {
	ServerID   string `json:"ServerId"`
	ExternalID string `json:"ExternalId"`
}

type describeAccessResponse struct {
	ServerID string              `json:"ServerId"`
	Access   describedAccessJSON `json:"Access"`
}

func (h *Handler) describeAccess(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *describeAccessRequest) (any, error) {
		a, err := h.transfer.DescribeAccess(ctx, req.ServerID, req.ExternalID)
		if err != nil {
			return nil, err
		}

		return describeAccessResponse{ServerID: req.ServerID, Access: describedAccessJSON{
			ExternalID:            a.ExternalID,
			Role:                  a.Role,
			HomeDirectory:         a.HomeDirectory,
			HomeDirectoryType:     a.HomeDirectoryType,
			HomeDirectoryMappings: homeDirMappingsToWire(a.HomeDirectoryMappings),
			Policy:                a.Policy,
			PosixProfile:          posixProfileToWire(a.PosixProfile),
		}}, nil
	})
}

type updateAccessRequest struct {
	ServerID              string                `json:"ServerId"`
	ExternalID            string                `json:"ExternalId"`
	Role                  *string               `json:"Role"`
	HomeDirectory         *string               `json:"HomeDirectory"`
	HomeDirectoryType     *string               `json:"HomeDirectoryType"`
	HomeDirectoryMappings []homeDirMapEntryJSON `json:"HomeDirectoryMappings"`
	Policy                *string               `json:"Policy"`
	PosixProfile          *posixProfileJSON     `json:"PosixProfile"`
}

//nolint:dupl // mirrors updateUser: the wire shapes are identical but typed per resource
func (h *Handler) updateAccess(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *updateAccessRequest) (any, error) {
		upd := driver.AccessUpdate{
			Role:                  req.Role,
			HomeDirectory:         req.HomeDirectory,
			HomeDirectoryType:     req.HomeDirectoryType,
			HomeDirectoryMappings: homeDirMappingsFromWire(req.HomeDirectoryMappings),
			Policy:                req.Policy,
			PosixProfile:          posixProfileFromWire(req.PosixProfile),
		}
		if err := h.transfer.UpdateAccess(ctx, req.ServerID, req.ExternalID, upd); err != nil {
			return nil, err
		}

		return accessKeyResponse{ServerID: req.ServerID, ExternalID: req.ExternalID}, nil
	})
}

func (h *Handler) deleteAccess(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *describeAccessRequest) (any, error) {
		if err := h.transfer.DeleteAccess(ctx, req.ServerID, req.ExternalID); err != nil {
			return nil, err
		}

		return struct{}{}, nil
	})
}

type listAccessesRequest struct {
	ServerID   string `json:"ServerId"`
	NextToken  string `json:"NextToken"`
	MaxResults int32  `json:"MaxResults"`
}

type listAccessesResponse struct {
	ServerID  string             `json:"ServerId"`
	Accesses  []listedAccessJSON `json:"Accesses"`
	NextToken string             `json:"NextToken,omitempty"`
}

func (h *Handler) listAccesses(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *listAccessesRequest) (any, error) {
		accesses, next, err := h.transfer.ListAccesses(ctx, req.ServerID,
			driver.Pagination{NextToken: req.NextToken, MaxResults: req.MaxResults})
		if err != nil {
			return nil, err
		}

		out := make([]listedAccessJSON, 0, len(accesses))
		for _, a := range accesses {
			out = append(out, listedAccessJSON{
				ExternalID: a.ExternalID, HomeDirectory: a.HomeDirectory,
				HomeDirectoryType: a.HomeDirectoryType, Role: a.Role,
			})
		}

		return listAccessesResponse{ServerID: req.ServerID, Accesses: out, NextToken: next}, nil
	})
}
