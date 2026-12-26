package cloudasset

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cloudasset/driver"
)

// serveFeedsCollection serves POST (create) and GET (list) of {parent}/feeds.
func (h *Handler) serveFeedsCollection(w http.ResponseWriter, r *http.Request, parent string) {
	switch r.Method {
	case http.MethodPost:
		h.createFeed(w, r, parent)
	case http.MethodGet:
		h.listFeeds(w, r, parent)
	default:
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED",
			"only POST and GET are supported on the feeds collection")
	}
}

func (h *Handler) createFeed(w http.ResponseWriter, r *http.Request, parent string) {
	body := readJSONBody(r)

	feedID := strOrEmpty(body["feedId"])
	if feedID == "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "feedId is required")
		return
	}

	feedBody, _ := body["feed"].(map[string]any)
	in := feedPatch(feedBody)

	created, err := h.assets.CreateFeed(r.Context(), &driver.Feed{
		Name:             parent + "/feeds/" + feedID,
		AssetNames:       in.AssetNames,
		AssetTypes:       in.AssetTypes,
		ContentType:      strOrEmpty(feedBody["contentType"]),
		Labels:           in.Labels,
		FeedOutputConfig: in.FeedOutputConfig,
		Condition:        in.Condition,
	})
	if cerrors.IsAlreadyExists(err) {
		writeError(w, http.StatusConflict, "ALREADY_EXISTS", cerrors.Message(err))
		return
	}

	writeFeed(w, created, err)
}

func (h *Handler) listFeeds(w http.ResponseWriter, r *http.Request, parent string) {
	feeds, err := h.assets.ListFeeds(r.Context(), parent)
	if err != nil {
		writeCErr(w, err)
		return
	}

	out := make([]map[string]any, 0, len(feeds))
	for i := range feeds {
		out = append(out, feedToWire(&feeds[i]))
	}

	writeJSON(w, http.StatusOK, map[string]any{"feeds": out})
}

// serveFeedItem serves GET, PATCH and DELETE of one feed.
func (h *Handler) serveFeedItem(w http.ResponseWriter, r *http.Request, name string) {
	switch r.Method {
	case http.MethodGet:
		f, err := h.assets.GetFeed(r.Context(), name)
		writeFeed(w, f, err)
	case http.MethodPatch:
		h.patchFeed(w, r, name)
	case http.MethodDelete:
		h.deleteFeed(w, r, name)
	default:
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED",
			"only GET, PATCH, DELETE are supported on a feed item")
	}
}

func (h *Handler) patchFeed(w http.ResponseWriter, r *http.Request, name string) {
	// The PATCH body is an UpdateFeedRequest: { "feed": {...}, "updateMask": ... }.
	feedBody, _ := readJSONBody(r)["feed"].(map[string]any)

	f, err := h.assets.UpdateFeed(r.Context(), name, feedPatch(feedBody))
	writeFeed(w, f, err)
}

func (h *Handler) deleteFeed(w http.ResponseWriter, r *http.Request, name string) {
	if err := h.assets.DeleteFeed(r.Context(), name); err != nil {
		writeCErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{})
}

func writeFeed(w http.ResponseWriter, f *driver.Feed, err error) {
	if err != nil {
		writeCErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, feedToWire(f))
}

// feedPatch reads the fields a feed body sets.
func feedPatch(body map[string]any) *driver.FeedPatch {
	p := &driver.FeedPatch{}

	if v, ok := body["assetNames"].([]any); ok {
		p.AssetNames = toStringSlice(v)
	}

	if v, ok := body["assetTypes"].([]any); ok {
		p.AssetTypes = toStringSlice(v)
	}

	if v, ok := body["contentType"].(string); ok {
		p.ContentType = &v
	}

	if v, ok := body["labels"].(map[string]any); ok {
		p.Labels = toStringMap(v)
	}

	p.FeedOutputConfig, _ = body["feedOutputConfig"].(map[string]any)
	p.Condition, _ = body["condition"].(map[string]any)

	return p
}

func toStringSlice(in []any) []string {
	out := make([]string, 0, len(in))

	for _, v := range in {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}

	return out
}

func toStringMap(in map[string]any) map[string]string {
	out := make(map[string]string, len(in))

	for k, v := range in {
		if s, ok := v.(string); ok {
			out[k] = s
		}
	}

	return out
}

func feedToWire(f *driver.Feed) map[string]any {
	out := map[string]any{
		"name": f.Name,
	}

	if len(f.AssetNames) > 0 {
		out["assetNames"] = f.AssetNames
	}

	if len(f.AssetTypes) > 0 {
		out["assetTypes"] = f.AssetTypes
	}

	if f.ContentType != "" {
		out["contentType"] = f.ContentType
	}

	if f.Labels != nil {
		out["labels"] = f.Labels
	}

	if f.FeedOutputConfig != nil {
		out["feedOutputConfig"] = f.FeedOutputConfig
	}

	if f.Condition != nil {
		out["condition"] = f.Condition
	}

	return out
}
