package monitor

import (
	insightsprov "github.com/stackshy/cloudemu/v2/providers/azure/insights"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// extraFields are the top-level fields besides location, tags and properties
// that a served type carries and that must round-trip.
func extraFields() []string {
	return []string{"kind", "plan", "identity", "etag"}
}

// resourceListResponse is the ARM list envelope. Value is always a non-nil slice
// so an empty list serializes as {"value":[]} rather than {"value":null}.
type resourceListResponse struct {
	Value []resourceResponse `json:"value"`
}

// resourceResponse is the ARM resource envelope.
type resourceResponse map[string]any

// resourceFromBody builds the stored resource a request body describes.
func resourceFromBody(rp *azurearm.ResourcePath, st servedType, body map[string]any) *insightsprov.Resource {
	res := &insightsprov.Resource{
		Subscription:  rp.Subscription,
		ResourceGroup: rp.ResourceGroup,
		Type:          st.typ,
		Name:          rp.ResourceName,
		Tags:          stringMap(body["tags"]),
	}

	res.Location, _ = body["location"].(string)
	res.Properties, _ = body["properties"].(map[string]any)

	for _, f := range extraFields() {
		if v, ok := body[f]; ok && v != nil {
			if res.Extra == nil {
				res.Extra = map[string]any{}
			}

			res.Extra[f] = v
		}
	}

	return res
}

func stringMap(v any) map[string]string {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}

	out := make(map[string]string, len(m))

	for k, val := range m {
		s, _ := val.(string)
		out[k] = s
	}

	return out
}

// JSON field names shared by the resource envelopes.
const (
	fieldID         = "id"
	fieldName       = "name"
	fieldType       = "type"
	fieldProperties = "properties"
)

// toResourceJSON renders a stored resource.
func toResourceJSON(st servedType, res *insightsprov.Resource) resourceResponse {
	location := res.Location
	if location == "" {
		location = defaultLocation
	}

	props := res.Properties
	if props == nil {
		props = map[string]any{}
	}

	out := resourceResponse{
		fieldID:         azurearm.BuildResourceID(res.Subscription, res.ResourceGroup, st.provider, st.typ, res.Name),
		fieldName:       res.Name,
		fieldType:       st.armNS + "/" + st.typ,
		"location":      location,
		fieldProperties: props,
	}

	if res.Tags != nil {
		out["tags"] = res.Tags
	}

	for k, v := range res.Extra {
		out[k] = v
	}

	return out
}

// mergeResource applies a PATCH body over a stored resource. location,
// properties and the extra top-level fields follow nil-mask semantics: a field
// the caller omits is preserved, a supplied one applies (properties merged
// key-by-key). tags do not merge: a resource-level PATCH sets the tag
// collection wholesale when the request carries a tags key (a populated map
// replaces, tags:{} wipes, an absent key leaves the stored set). The merge is
// a fresh resource, so the stored one is not mutated.
func mergeResource(existing, patch *insightsprov.Resource, body map[string]any) *insightsprov.Resource {
	merged := &insightsprov.Resource{
		Subscription:  existing.Subscription,
		ResourceGroup: existing.ResourceGroup,
		Type:          existing.Type,
		Name:          existing.Name,
		Location:      existing.Location,
		Tags:          existing.Tags,
		Properties:    mergeAnyMap(existing.Properties, patch.Properties),
		Extra:         mergeAnyMap(existing.Extra, patch.Extra),
	}

	if patch.Location != "" {
		merged.Location = patch.Location
	}

	if v, ok := body["tags"]; ok && v != nil {
		merged.Tags = replacementTags(patch.Tags)
	}

	return merged
}

// replacementTags normalizes a PATCH body's tags for wholesale replacement: a
// populated map is kept, an empty map ({}) wipes the stored set to nil.
func replacementTags(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}

	return in
}

// mergeAnyMap overlays overlay onto a copy of base, preserving base keys the
// overlay omits. Returns nil only when both are nil.
func mergeAnyMap(base, overlay map[string]any) map[string]any {
	if base == nil && overlay == nil {
		return nil
	}

	out := make(map[string]any, len(base)+len(overlay))
	for k, v := range base {
		out[k] = v
	}

	for k, v := range overlay {
		out[k] = v
	}

	return out
}
