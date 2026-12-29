package resourcegraph

import (
	"net/http"
	"sort"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/predefinedtags/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

// GET /subscriptions/{sub}/tagNames lists every tag name in use in the
// subscription with how many resources and groups carry it, and under each name
// the values in use, see
// https://learn.microsoft.com/en-us/rest/api/resources/tags/list
//
// The counts come from the same inventory the generic resources listing reads,
// plus the tags of the resource groups themselves.

const tagCountTotal = "Total"

// tagNamesRoute reports the subscription of a /subscriptions/{sub}/tagNames path.
func tagNamesRoute(urlPath string) (sub string, ok bool) {
	parts := strings.Split(strings.Trim(urlPath, "/"), "/")
	if len(parts) != 3 || !strings.EqualFold(parts[0], "subscriptions") || !strings.EqualFold(parts[2], "tagNames") {
		return "", false
	}

	return parts[1], true
}

// SetResourceGroupTags installs the source of resource-group tags for the
// tagNames listing: it returns the tag set of every group in a subscription.
func (h *ResourcesHandler) SetResourceGroupTags(fn func(sub string) []map[string]string) {
	h.groupTags = fn
}

type tagCount struct {
	Type  string `json:"type"`
	Value int    `json:"value"`
}

type tagValueDetails struct {
	ID    string   `json:"id"`
	Value string   `json:"tagValue"`
	Count tagCount `json:"count"`
}

type tagDetails struct {
	ID     string            `json:"id"`
	Name   string            `json:"tagName"`
	Count  tagCount          `json:"count"`
	Values []tagValueDetails `json:"values"`
}

// tagsListResult is the TagsListResult envelope.
type tagsListResult struct {
	Value []tagDetails `json:"value"`
}

type tagTally struct {
	name   string
	total  int
	values map[string]int
}

func (h *ResourcesHandler) serveTagNames(w http.ResponseWriter, r *http.Request, sub string) {
	tally, err := h.tagTally(r, sub)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	// Predefined names and values are listed even while nothing carries them.
	predefined, err := h.predefinedNames(r, sub)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	for _, n := range predefined {
		t := tally.entry(n.Name)
		for _, v := range n.Values {
			t.values[v] += 0
		}
	}

	azurearm.WriteJSON(w, http.StatusOK, tagsListResult{Value: renderTagDetails(sub, tally)})
}

func (h *ResourcesHandler) predefinedNames(r *http.Request, sub string) ([]driver.Name, error) {
	if h.tags == nil {
		return nil, nil
	}

	return h.tags.ListTagNames(r.Context(), sub)
}

// tagTallies counts tag names and values by lower-cased name.
type tagTallies map[string]*tagTally

// entry returns the tally of a name, creating an empty one.
func (t tagTallies) entry(name string) *tagTally {
	e := t[strings.ToLower(name)]
	if e == nil {
		e = &tagTally{name: name, values: map[string]int{}}
		t[strings.ToLower(name)] = e
	}

	return e
}

// tagTally counts the tags in use in a subscription: on its resources and on
// its resource groups.
func (h *ResourcesHandler) tagTally(r *http.Request, sub string) (tagTallies, error) {
	all, err := h.engine.ListAll(r.Context())
	if err != nil {
		return nil, err
	}

	tally := tagTallies{}

	add := func(tags map[string]string) {
		for k, v := range tags {
			t := tally.entry(k)
			t.total++
			t.values[v]++
		}
	}

	for i := range all {
		if resourceToWire(&all[i], sub)[colType] == azureTypeSubnet || !h.countsIn(&all[i], sub) {
			continue
		}

		add(resourcediscovery.StripInternalTags(all[i].Tags))
	}

	if h.groupTags != nil {
		for _, tags := range h.groupTags(sub) {
			add(tags)
		}
	}

	return tally, nil
}

// countsIn reports whether a resource belongs to subscription sub for the tag
// counts. The inventory is one estate that reports under whichever subscription
// the caller uses, so a resource counts unless its id names a different
// subscription than both the requested one and the estate's own.
func (h *ResourcesHandler) countsIn(r *resourcediscovery.Resource, sub string) bool {
	owner := extractSubscription(r.ARN)

	return owner == "" || strings.EqualFold(owner, sub) || strings.EqualFold(owner, h.subscriptionID)
}

// renderTagDetails turns the tally into TagDetails sorted by name, values sorted
// within each name, so the listing is stable.
func renderTagDetails(sub string, tally tagTallies) []tagDetails {
	out := make([]tagDetails, 0, len(tally))

	for _, t := range tally {
		id := "/subscriptions/" + sub + "/tagNames/" + t.name
		d := tagDetails{ID: id, Name: t.name, Count: tagCount{Type: tagCountTotal, Value: t.total}}

		for v, n := range t.values {
			d.Values = append(d.Values, tagValueDetails{
				ID: id + "/tagValues/" + v, Value: v, Count: tagCount{Type: tagCountTotal, Value: n},
			})
		}

		sort.Slice(d.Values, func(i, j int) bool { return d.Values[i].Value < d.Values[j].Value })

		out = append(out, d)
	}

	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })

	return out
}

// HasNamespace reports whether subscription sub has a resource of the provider
// namespace. It uses the listings' ownership rule: a resource whose id names
// another subscription does not count, while the estate's own resources (the
// Azure provider keeps every resource under its one subscription id) count for
// any caller subscription.
func (h *ResourcesHandler) HasNamespace(r *http.Request, sub, namespace string) bool {
	all, err := h.engine.ListAll(r.Context())
	if err != nil {
		return false
	}

	marker := "/providers/" + strings.ToLower(namespace) + "/"

	for i := range all {
		if h.countsIn(&all[i], sub) && strings.Contains(strings.ToLower(all[i].ARN), marker) {
			return true
		}
	}

	return false
}
