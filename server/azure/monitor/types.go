package monitor

import (
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	insightsdriver "github.com/stackshy/cloudemu/v2/services/insights/driver"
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
func resourceFromBody(rp *azurearm.ResourcePath, st servedType, body map[string]any) *insightsdriver.Resource {
	res := &insightsdriver.Resource{
		Subscription:  rp.Subscription,
		ResourceGroup: rp.ResourceGroup,
		Type:          st.typ,
		Name:          rp.ResourceName,
		Tags:          stringMap(body["tags"]),
	}

	res.Location, _ = body["location"].(string)
	res.Properties, _ = body["properties"].(map[string]any)

	res.Extra = extraFromBody(body)

	return res
}

// updateFromBody builds the update a PATCH body describes. Tags replace the
// stored set as a whole when the body carries them, as every resource-level
// PATCH in ARM does.
func updateFromBody(body map[string]any) *insightsdriver.ResourceUpdate {
	up := &insightsdriver.ResourceUpdate{SetTags: body["tags"] != nil, Tags: stringMap(body["tags"]), Extra: extraFromBody(body)}

	up.Location, _ = body["location"].(string)
	up.Properties, _ = body["properties"].(map[string]any)

	return up
}

func extraFromBody(body map[string]any) map[string]any {
	var extra map[string]any

	for _, f := range extraFields() {
		if v, ok := body[f]; ok && v != nil {
			if extra == nil {
				extra = map[string]any{}
			}

			extra[f] = v
		}
	}

	return extra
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
func toResourceJSON(st servedType, res *insightsdriver.Resource) resourceResponse {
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
