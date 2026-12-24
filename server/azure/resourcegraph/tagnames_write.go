package resourcegraph

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/providers/azure/predefinedtags"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// Predefined tags, see https://learn.microsoft.com/en-us/rest/api/resources/tags
// (api-version 2021-04-01):
//
//	PUT    /subscriptions/{s}/tagNames/{name}                    : Create Or Update (201 new, 200 existing)
//	DELETE /subscriptions/{s}/tagNames/{name}                    : Delete (200, 204 when missing)
//	PUT    /subscriptions/{s}/tagNames/{name}/tagValues/{value}  : Create Or Update Value
//	DELETE /subscriptions/{s}/tagNames/{name}/tagValues/{value}  : Delete Value
//
// The rules (reserved prefixes, lengths, in-use refusal) live in
// providers/azure/predefinedtags; this file counts usage and translates.

const (
	tagNamePathLen  = 4
	tagValuePathLen = 6
)

// tagWriteRoute is a parsed predefined-tag path. value is empty for a name.
type tagWriteRoute struct {
	sub, name, value string
	isValue          bool
}

func parseTagWriteRoute(urlPath string) (tagWriteRoute, bool) {
	p := strings.Split(strings.Trim(urlPath, "/"), "/")
	if len(p) < tagNamePathLen || !strings.EqualFold(p[0], "subscriptions") || !strings.EqualFold(p[2], "tagNames") || p[3] == "" {
		return tagWriteRoute{}, false
	}

	switch {
	case len(p) == tagNamePathLen:
		return tagWriteRoute{sub: p[1], name: p[3]}, true
	case len(p) == tagValuePathLen && strings.EqualFold(p[4], "tagValues"):
		return tagWriteRoute{sub: p[1], name: p[3], value: p[5], isValue: true}, true
	}

	return tagWriteRoute{}, false
}

// SetPredefinedTags installs the persisted predefined-tag store. A nil store
// keeps the handler's private one.
func (h *ResourcesHandler) SetPredefinedTags(store *predefinedtags.Mock) {
	if store != nil {
		h.tags = store
	}
}

func (h *ResourcesHandler) predefinedTags() *predefinedtags.Mock { return h.tags }

func (h *ResourcesHandler) serveTagWrite(w http.ResponseWriter, r *http.Request, rt tagWriteRoute) {
	tally, err := h.tagTally(r, rt.sub)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	used := tally[strings.ToLower(rt.name)]

	switch {
	case r.Method == http.MethodPut && rt.isValue:
		h.putTagValue(w, rt, used)
	case r.Method == http.MethodPut:
		h.putTagName(w, rt, used)
	case rt.isValue:
		h.deleteTag(w, func() (bool, error) {
			return h.predefinedTags().DeleteValue(rt.sub, rt.name, rt.value, used != nil && used.values[rt.value] > 0)
		})
	default:
		h.deleteTag(w, func() (bool, error) {
			return h.predefinedTags().DeleteName(rt.sub, rt.name, used != nil && used.total > 0)
		})
	}
}

func (h *ResourcesHandler) putTagName(w http.ResponseWriter, rt tagWriteRoute, used *tagTally) {
	n, created, err := h.predefinedTags().CreateName(rt.sub, rt.name)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	t := &tagTally{name: n.Name, values: map[string]int{}}
	if used != nil {
		t = used
	}

	for _, v := range n.Values {
		t.values[v] += 0
	}

	azurearm.WriteJSON(w, createdStatus(created), renderTagDetails(rt.sub, tagTallies{"": t})[0])
}

func (h *ResourcesHandler) putTagValue(w http.ResponseWriter, rt tagWriteRoute, used *tagTally) {
	n, created, err := h.predefinedTags().CreateValue(rt.sub, rt.name, rt.value)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	count := 0
	if used != nil {
		count = used.values[rt.value]
	}

	id := "/subscriptions/" + rt.sub + "/tagNames/" + n.Name + "/tagValues/" + rt.value

	azurearm.WriteJSON(w, createdStatus(created), tagValueDetails{
		ID: id, Value: rt.value, Count: tagCount{Type: tagCountTotal, Value: count},
	})
}

// deleteTag answers 200 when del removed something and 204 when there was
// nothing to remove.
func (*ResourcesHandler) deleteTag(w http.ResponseWriter, del func() (bool, error)) {
	existed, err := del()
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	if existed {
		w.WriteHeader(http.StatusOK)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func createdStatus(created bool) int {
	if created {
		return http.StatusCreated
	}

	return http.StatusOK
}
