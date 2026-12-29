package configservice

import (
	"context"
	"net/http"
)

type deliverSnapshotResp struct {
	ConfigSnapshotID string `json:"configSnapshotId,omitempty"`
}

func (h *Handler) deliverConfigSnapshot(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *channelNameReq) (any, error) {
		id, err := h.cfg.DeliverConfigSnapshot(ctx, req.DeliveryChannelName)
		if err != nil {
			return nil, err
		}

		return deliverSnapshotResp{ConfigSnapshotID: id}, nil
	})
}
