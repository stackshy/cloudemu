package wafv2

import (
	"context"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	wafdriver "github.com/stackshy/cloudemu/v2/services/wafv2/driver"
)

// managedRuleSets returns the driver's managed rule set operations.
func (h *Handler) managedRuleSets() (wafdriver.ManagedRuleSets, error) {
	sets, ok := h.waf.(wafdriver.ManagedRuleSets)
	if !ok {
		return nil, cerrors.New(cerrors.Unimplemented, "managed rule sets are not supported")
	}

	return sets, nil
}

func (h *Handler) listManagedRuleSets(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(_ *Handler, _ context.Context, _ *scopeRequest) (any, error) {
		return listManagedRuleSetsResponse{ManagedRuleSets: emptyRaw()}, nil
	})
}

func (h *Handler) getManagedRuleSet(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *getManagedRuleSetRequest) (any, error) {
		sets, err := h.managedRuleSets()
		if err != nil {
			return nil, err
		}

		return nil, sets.GetManagedRuleSet(ctx, req.Scope, req.Name, req.ID)
	})
}

func (h *Handler) putManagedRuleSetVersions(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *putManagedRuleSetVersionsRequest) (any, error) {
		sets, err := h.managedRuleSets()
		if err != nil {
			return nil, err
		}

		return nil, sets.PutManagedRuleSetVersions(ctx, req.Scope, req.Name, req.ID)
	})
}

func (h *Handler) updateManagedRuleSetVersionExpiryDate(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *updateManagedRuleSetVersionExpiryDateRequest) (any, error) {
		sets, err := h.managedRuleSets()
		if err != nil {
			return nil, err
		}

		return nil, sets.UpdateManagedRuleSetVersionExpiryDate(ctx, req.Scope, req.Name, req.ID)
	})
}
