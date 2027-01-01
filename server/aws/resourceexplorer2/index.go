package resourceexplorer2

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/resourceexplorer2/driver"
)

type createIndexResponse struct {
	Arn       string `json:"Arn"`
	State     string `json:"State"`
	CreatedAt string `json:"CreatedAt"`
}

type changeIndexResponse struct {
	Arn           string `json:"Arn"`
	State         string `json:"State"`
	LastUpdatedAt string `json:"LastUpdatedAt"`
	Type          string `json:"Type,omitempty"`
}

func (h *Handler) createIndex(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ClientToken string            `json:"ClientToken"`
		Tags        map[string]string `json:"Tags"`
	}

	if !decode(w, r, &req) {
		return
	}

	idx, err := h.newIndex(r.Context(), driver.CreateIndexInput{ClientToken: req.ClientToken, Tags: req.Tags})
	if err != nil {
		writeErr(w, err)
		return
	}

	reply(w, createIndexResponse{Arn: idx.ARN, State: idx.State, CreatedAt: timestamp(idx.CreatedAt)}, nil)
}

func (h *Handler) getIndex(w http.ResponseWriter, r *http.Request) {
	idx, err := h.rx.GetIndex(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}

	reply(w, getIndexResponse{
		Arn: idx.ARN, Type: idx.Type, State: idx.State,
		CreatedAt: timestamp(idx.CreatedAt), LastUpdatedAt: timestamp(idx.UpdatedAt),
		ReplicatingFrom: idx.ReplicatingFrom, ReplicatingTo: idx.ReplicatingTo,
		Tags: nonNilTags(idx.Tags),
	}, nil)
}

func (h *Handler) deleteIndex(w http.ResponseWriter, r *http.Request) {
	var req arnRequest
	if !decode(w, r, &req) {
		return
	}

	idx, at, err := h.rx.DeleteIndex(r.Context(), req.Arn)
	if err != nil {
		writeErr(w, err)
		return
	}

	reply(w, changeIndexResponse{Arn: idx.ARN, State: driver.IndexStateDeleting, LastUpdatedAt: timestamp(at)}, nil)
}

func (h *Handler) updateIndexType(w http.ResponseWriter, r *http.Request) {
	var req struct {
		arnRequest
		Type string `json:"Type"`
	}

	if !decode(w, r, &req) {
		return
	}

	idx, err := h.rx.UpdateIndexType(r.Context(), req.Arn, req.Type)
	if err != nil {
		writeErr(w, err)
		return
	}

	reply(w, changeIndexResponse{
		Arn: idx.ARN, State: idx.State, LastUpdatedAt: timestamp(idx.UpdatedAt), Type: idx.Type,
	}, nil)
}

func (h *Handler) listIndexes(w http.ResponseWriter, r *http.Request) {
	var req struct {
		pageRequest
		Regions []string `json:"Regions"`
		Type    string   `json:"Type"`
	}

	if !decode(w, r, &req) {
		return
	}

	list, next, err := h.indexesPage(r.Context(), driver.ListIndexesInput{Page: req.page(), Regions: req.Regions, Type: req.Type})
	reply(w, toIndexList(list, next), err)
}

func (h *Handler) listIndexesForMembers(w http.ResponseWriter, r *http.Request) {
	var req struct {
		pageRequest
		AccountIDList []string `json:"AccountIdList"`
	}

	if !decode(w, r, &req) {
		return
	}

	list, next, err := h.rx.ListIndexesForMembers(r.Context(), driver.ListMemberIndexesInput{Page: req.page(), AccountIDs: req.AccountIDList})
	reply(w, toIndexList(list, next), err)
}
