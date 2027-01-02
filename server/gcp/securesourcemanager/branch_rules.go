package securesourcemanager

import (
	"encoding/json"
	"maps"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	ssmdriver "github.com/stackshy/cloudemu/v2/services/securesourcemanager/driver"
)

const (
	nextPageTokenKey = "nextPageToken"
	queryTrue        = "true"
)

const branchRuleTypeURL = "type.googleapis.com/google.cloud.securesourcemanager.v1.BranchRule"

// serveBranchRule dispatches /repositories/{repo}/branchRules[/{id}] requests.
func (h *Handler) serveBranchRule(w http.ResponseWriter, r *http.Request, rt *route) {
	if strings.Contains(rt.name, ":") { // branch rules define no custom verbs (no IAM)
		gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, "unsupported verb on branch rule"))
		return
	}

	if rt.name == "" {
		switch r.Method {
		case http.MethodPost:
			h.createBranchRule(w, r, rt)
		case http.MethodGet:
			h.listBranchRules(w, r, rt)
		default:
			writeMethodNotAllowed(w)
		}

		return
	}

	switch r.Method {
	case http.MethodGet:
		h.getBranchRule(w, r, rt)
	case http.MethodPatch:
		h.patchBranchRule(w, r, rt)
	case http.MethodDelete:
		h.deleteBranchRule(w, r, rt)
	default:
		writeMethodNotAllowed(w)
	}
}

// branchRuleJSON renders a branch rule as wire JSON.
func branchRuleJSON(res *ssmdriver.Resource) (json.RawMessage, error) {
	m := make(map[string]json.RawMessage)
	maps.Copy(m, res.Fields)

	if err := putJSON(m, "name", resourceName(repositoriesColl, res.Project, res.Location, res.Repository)+
		"/"+branchRulesColl+"/"+res.ID); err != nil {
		return nil, err
	}

	if err := putJSON(m, "createTime", formatTime(res.CreateTime)); err != nil {
		return nil, err
	}

	if err := putJSON(m, "updateTime", formatTime(res.UpdateTime)); err != nil {
		return nil, err
	}

	return json.Marshal(m)
}

func writeBranchRuleOp(w http.ResponseWriter, op *ssmdriver.Operation, res *ssmdriver.Resource) {
	raw, err := branchRuleJSON(res)
	if err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.Internal, err.Error()))
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, operationJSON{
		Name: op.Name, Done: true,
		Metadata: gcprest.OperationMetadata(opMetaTypeURL, op.CreateTime, op.TargetName, op.Type),
		Response: branchRuleAny(raw),
	})
}

// branchRuleAny is a branch rule as the response of an operation.
func branchRuleAny(raw json.RawMessage) json.RawMessage {
	return (&collection{typeURL: branchRuleTypeURL}).responseAny(raw)
}

func (h *Handler) createBranchRule(w http.ResponseWriter, r *http.Request, rt *route) {
	fields, bodyName, ok := decodeBody(w, r)
	if !ok {
		return
	}

	id := clientID(r, "branchRuleId")
	if id == "" {
		id = lastSegment(bodyName)
	}

	res, op, err := h.db.CreateBranchRule(r.Context(), &ssmdriver.Config{
		Project: rt.project, Location: rt.location, Repository: rt.repo, ID: id, Fields: fields,
	})
	if err != nil {
		writeCErr(w, err)
		return
	}

	writeBranchRuleOp(w, op, res)
}

func (h *Handler) getBranchRule(w http.ResponseWriter, r *http.Request, rt *route) {
	res, err := h.db.GetBranchRule(r.Context(), rt.project, rt.location, rt.repo, rt.name)
	if err != nil {
		writeCErr(w, err)
		return
	}

	raw, err := branchRuleJSON(res)
	if err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.Internal, err.Error()))
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, raw)
}

func (h *Handler) listBranchRules(w http.ResponseWriter, r *http.Request, rt *route) {
	all, err := h.db.ListBranchRules(r.Context(), rt.project, rt.location, rt.repo)
	if err != nil {
		writeCErr(w, err)
		return
	}

	page, err := pagination.KeyedPage(all,
		func(v ssmdriver.Resource) []string { return []string{v.ID, v.Location} }, pagination.Ascending,
		r.URL.Query().Get("pageToken"), pageSize(r))
	if err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "invalid pageToken"))
		return
	}

	items := make([]json.RawMessage, 0, len(page.Items))

	for i := range page.Items {
		raw, mErr := branchRuleJSON(&page.Items[i])
		if mErr != nil {
			gcprest.WriteCErr(w, cerrors.New(cerrors.Internal, mErr.Error()))
			return
		}

		items = append(items, raw)
	}

	gcprest.WriteJSON(w, http.StatusOK, map[string]any{
		"branchRules":    items,
		nextPageTokenKey: page.NextPageToken,
	})
}

func (h *Handler) patchBranchRule(w http.ResponseWriter, r *http.Request, rt *route) {
	fields, _, ok := decodeBody(w, r)
	if !ok {
		return
	}

	// etag is not an output key for decodeBody, so it is already preserved.
	res, op, err := h.db.PatchBranchRule(r.Context(), &ssmdriver.Config{
		Project: rt.project, Location: rt.location, Repository: rt.repo, ID: rt.name, Fields: fields,
	}, parseMask(r.URL.Query().Get("updateMask")), r.URL.Query().Get("validateOnly") == queryTrue)
	if err != nil {
		writeCErr(w, err)
		return
	}

	writeBranchRuleOp(w, op, res)
}

func (h *Handler) deleteBranchRule(w http.ResponseWriter, r *http.Request, rt *route) {
	op, err := h.db.DeleteBranchRule(r.Context(), rt.project, rt.location, rt.repo, rt.name,
		r.URL.Query().Get("allowMissing") == queryTrue)
	if err != nil {
		writeCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, operationJSON{
		Name: op.Name, Done: true,
		Metadata: gcprest.OperationMetadata(opMetaTypeURL, op.CreateTime, op.TargetName, op.Type),
		Response: gcprest.EmptyAny(),
	})
}
