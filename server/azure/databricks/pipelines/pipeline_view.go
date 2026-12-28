package pipelines

import (
	"encoding/json"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

type listResponse struct {
	Statuses []statusView `json:"statuses"`
}

// statusView is a pipeline as the list shows it.
type statusView struct {
	PipelineID    string       `json:"pipeline_id"`
	Name          string       `json:"name"`
	State         string       `json:"state"`
	CreatorName   string       `json:"creator_user_name"`
	RunAsName     string       `json:"run_as_user_name"`
	LatestUpdates []updateView `json:"latest_updates,omitempty"`
}

type updateView struct {
	UpdateID     string `json:"update_id"`
	State        string `json:"state"`
	CreationTime string `json:"creation_time"`
}

type pipelineView struct {
	statusView
	LastModified int64                      `json:"last_modified"`
	Spec         map[string]json.RawMessage `json:"spec"`
}

func viewStatus(p *driver.Pipeline) statusView {
	v := statusView{PipelineID: p.ID, Name: p.Name, State: p.State, CreatorName: p.Creator, RunAsName: p.Creator}

	if u := p.LatestUpdate; u != nil {
		v.LatestUpdates = []updateView{{
			UpdateID: u.ID, State: u.State, CreationTime: u.CreatedAt.Format("2006-01-02T15:04:05.000Z"),
		}}
	}

	return v
}

// viewPipeline adds the spec, which carries the id and the storage Databricks
// chose.
func viewPipeline(p *driver.Pipeline) pipelineView {
	v := pipelineView{statusView: viewStatus(p), LastModified: p.ModifiedAt.UnixMilli(), Spec: map[string]json.RawMessage{}}

	// Settings came through decodeSpec and is a JSON object.
	_ = json.Unmarshal(p.Settings, &v.Spec)

	for field, text := range map[string]string{fieldID: p.ID, "name": p.Name, "storage": p.Storage} {
		if text == "" {
			continue
		}

		if b, err := json.Marshal(text); err == nil {
			v.Spec[field] = b
		}
	}

	return v
}

// requestFields are part of a create or edit request and not of the spec.
func requestFields() []string {
	return []string{fieldPipelineID, "allow_duplicate_names", "dry_run", "expected_last_modified", "run_as", fieldID}
}

func decodeSpec(w http.ResponseWriter, r *http.Request) (spec driver.PipelineSpec, ok bool) {
	var fields map[string]json.RawMessage
	if !decode(w, r, &fields) {
		return spec, false
	}

	for _, f := range requestFields() {
		delete(fields, f)
	}

	b, err := json.Marshal(fields)
	if err != nil {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, "invalid JSON: "+err.Error()))

		return spec, false
	}

	var named struct {
		Name    string `json:"name"`
		Storage string `json:"storage"`
		Catalog string `json:"catalog"`
	}

	if err := json.Unmarshal(b, &named); err != nil {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, "invalid JSON: "+err.Error()))

		return spec, false
	}

	return driver.PipelineSpec{Name: named.Name, Storage: named.Storage, Catalog: named.Catalog, Settings: b}, true
}
