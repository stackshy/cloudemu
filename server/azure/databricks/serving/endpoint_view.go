package serving

import (
	"cmp"
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

// Endpoint state values mirroring serving.EndpointStateConfigUpdate and
// serving.EndpointStateReady. Every endpoint is reported terminal so the SDK
// Create/UpdateConfig waiters resolve immediately.
const (
	configUpdateNotUpdating = "NOT_UPDATING"
	stateReady              = "READY"
)

type tagJSON struct {
	Key   string `json:"key"`
	Value string `json:"value,omitempty"`
}

type createRequest struct {
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Config      configJSON `json:"config"`
	Tags        []tagJSON  `json:"tags"`
}

type patchTagsRequest struct {
	Add    []tagJSON `json:"add_tags"`
	Delete []string  `json:"delete_tags"`
}

type tagsResponse struct {
	Tags []tagJSON `json:"tags"`
}

// configJSON is what an endpoint serves, in requests and answers.
type configJSON struct {
	ServedEntities []json.RawMessage `json:"served_entities,omitempty"`
	ServedModels   []json.RawMessage `json:"served_models,omitempty"`
	TrafficConfig  json.RawMessage   `json:"traffic_config,omitempty"`
	ConfigVersion  int64             `json:"config_version,omitempty"`
}

type listResponse struct {
	Endpoints []endpointView `json:"endpoints"`
}

type stateView struct {
	ConfigUpdate string `json:"config_update"`
	Ready        string `json:"ready"`
}

type endpointView struct {
	Name                 string     `json:"name"`
	ID                   string     `json:"id"`
	Creator              string     `json:"creator"`
	Description          string     `json:"description,omitempty"`
	CreationTimestamp    int64      `json:"creation_timestamp"`
	LastUpdatedTimestamp int64      `json:"last_updated_timestamp"`
	State                stateView  `json:"state"`
	Config               configJSON `json:"config"`
	Tags                 []tagJSON  `json:"tags,omitempty"`
}

func (in *createRequest) config() driver.ServingEndpointConfig {
	return driver.ServingEndpointConfig{
		Name: in.Name, Description: in.Description, Config: in.Config.config(), Tags: tagsOf(in.Tags),
	}
}

func (in *configJSON) config() driver.ServingConfig {
	return driver.ServingConfig{
		Entities: entities(in.ServedEntities), Models: entities(in.ServedModels), Traffic: in.TrafficConfig,
	}
}

// entities reads the name, model and version of every served entity. An entity
// of an external model names it one level down.
func entities(in []json.RawMessage) []driver.ServedEntity {
	out := make([]driver.ServedEntity, 0, len(in))

	for _, raw := range in {
		var e struct {
			Name          string `json:"name"`
			EntityName    string `json:"entity_name"`
			EntityVersion string `json:"entity_version"`
			ModelName     string `json:"model_name"`
			ModelVersion  string `json:"model_version"`
			ExternalModel struct {
				Name string `json:"name"`
			} `json:"external_model"`
		}

		// A field of another type stays as it was sent, in Settings.
		_ = json.Unmarshal(raw, &e)

		out = append(out, driver.ServedEntity{
			Name: e.Name, Entity: cmp.Or(e.EntityName, e.ModelName, e.ExternalModel.Name),
			Version: cmp.Or(e.EntityVersion, e.ModelVersion), Settings: raw,
		})
	}

	return out
}

func viewEntities(in []driver.ServedEntity) []json.RawMessage {
	out := make([]json.RawMessage, 0, len(in))

	for _, e := range in {
		var fields map[string]any
		if err := json.Unmarshal(e.Settings, &fields); err != nil || fields == nil {
			fields = map[string]any{}
		}

		fields["name"] = e.Name

		if b, err := json.Marshal(fields); err == nil {
			out = append(out, b)
		}
	}

	return out
}

// viewSummary renders an endpoint as the list shows it.
func viewSummary(ep *driver.ServingEndpoint) endpointView {
	return endpointView{
		Name: ep.Name, ID: ep.ID, Creator: ep.Creator, Description: ep.Description,
		CreationTimestamp: ep.CreatedAt.UnixMilli(), LastUpdatedTimestamp: ep.UpdatedAt.UnixMilli(),
		State:  stateView{ConfigUpdate: configUpdateNotUpdating, Ready: stateReady},
		Config: configJSON{ServedEntities: viewEntities(ep.Config.Entities), ServedModels: viewEntities(ep.Config.Models)},
		Tags:   viewTags(ep.Tags),
	}
}

// viewDetailed adds what only a single endpoint shows.
func viewDetailed(ep *driver.ServingEndpoint) endpointView {
	v := viewSummary(ep)
	v.Config.TrafficConfig, v.Config.ConfigVersion = ep.Config.Traffic, ep.ConfigVersion

	return v
}

func tagsOf(in []tagJSON) []driver.ServingTag {
	out := make([]driver.ServingTag, 0, len(in))
	for _, t := range in {
		out = append(out, driver.ServingTag(t))
	}

	return out
}

func viewTags(in []driver.ServingTag) []tagJSON {
	out := make([]tagJSON, 0, len(in))
	for _, t := range in {
		out = append(out, tagJSON(t))
	}

	return out
}
