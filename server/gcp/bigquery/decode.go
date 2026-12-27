package bigquery

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/services/bigquery/driver"
)

// maxBodyBytes caps an incoming request body. A table with a large schema is
// still well under 4 MiB.
const maxBodyBytes = 4 << 20

// readBody reads the (capped) request body, writing a 400 and returning
// ok=false on a read error.
func readBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	body, err := io.ReadAll(r.Body)
	if err != nil {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
		return nil, false
	}

	return body, true
}

// decodeJSON unmarshals body into v, writing a 400 and returning false on error.
// An empty body decodes to the zero value (a PATCH may legitimately be empty).
func decodeJSON(w http.ResponseWriter, body []byte, v any) bool {
	if len(body) == 0 {
		return true
	}

	if err := json.Unmarshal(body, v); err != nil {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
		return false
	}

	return true
}

// presentKeys returns the set of top-level JSON keys in body, so patch/update
// can tell an omitted field from one sent empty.
func presentKeys(body []byte) map[string]bool {
	out := map[string]bool{}
	if len(body) == 0 {
		return out
	}

	var raw map[string]json.RawMessage
	if json.Unmarshal(body, &raw) != nil {
		return out
	}

	for k := range raw {
		out[k] = true
	}

	return out
}

// ifMatch returns the etags of the If-Match header, without quotes, because
// BigQuery clients send the etag bare. It is nil when the header is absent or
// just "*", which any version of the resource matches. A weak etag (W/"...")
// keeps its prefix, so it matches none: If-Match compares strongly.
func ifMatch(r *http.Request) []string {
	header := strings.TrimSpace(strings.Join(r.Header.Values("If-Match"), ","))
	if header == "" || header == "*" {
		return nil
	}

	var etags []string

	for _, tag := range splitEtags(header) {
		if inner, ok := strings.CutPrefix(tag, `"`); ok {
			if value, closed := strings.CutSuffix(inner, `"`); closed {
				tag = value
			}
		}

		etags = append(etags, tag)
	}

	return etags
}

// splitEtags splits an etag list at its commas, except those inside a quoted
// etag, where a comma is an ordinary character.
func splitEtags(list string) []string {
	var tags []string

	start, quoted := 0, false

	for i := range len(list) {
		switch {
		case list[i] == '"':
			quoted = !quoted
		case list[i] == ',' && !quoted:
			tags = append(tags, strings.TrimSpace(list[start:i]))
			start = i + 1
		}
	}

	return append(tags, strings.TrimSpace(list[start:]))
}

// writeUpdateErr writes the error of a dataset or table update. The only failed
// precondition there is an etag mismatch, which is 412 and not the 409 of other
// failed preconditions.
func writeUpdateErr(w http.ResponseWriter, err error) {
	if cerrors.IsFailedPrecondition(err) {
		gcprest.WriteError(w, http.StatusPreconditionFailed, "conditionNotMet", cerrors.Message(err))
		return
	}

	gcprest.WriteCErr(w, err)
}

// labelsFromBody splits the labels object of a PATCH/PUT body into the values
// to store and the keys sent as null, which BigQuery deletes. Both are nil when
// the body omits labels or sends null for the whole object. The caller has
// already decoded body, so a malformed one cannot reach here.
func labelsFromBody(body []byte) (values map[string]string, removed []string) {
	var raw struct {
		Labels map[string]*string `json:"labels"`
	}

	if len(body) == 0 || json.Unmarshal(body, &raw) != nil || raw.Labels == nil {
		return nil, nil
	}

	values = map[string]string{}

	for k, v := range raw.Labels {
		if v == nil {
			removed = append(removed, k)
			continue
		}

		values[k] = *v
	}

	return values, removed
}

// datasetPatchFromBody builds a DatasetPatch from a PATCH/PUT body, using the
// present-key set so an omitted field stays nil (untouched on merge, cleared on
// replace) while a supplied one is applied.
func datasetPatchFromBody(w http.ResponseWriter, body []byte) (*driver.DatasetPatch, bool) {
	var wd wireDataset
	if !decodeJSON(w, body, &wd) {
		return nil, false
	}

	keys := presentKeys(body)
	labels, removed := labelsFromBody(body)
	patch := &driver.DatasetPatch{Etag: wd.Etag, Labels: labels, LabelsSet: keys["labels"], LabelsRemoved: removed}

	if ref := wd.DatasetReference; ref != nil {
		patch.Reference = &driver.DatasetReference{ProjectID: ref.ProjectID, DatasetID: ref.DatasetID}
	}

	if keys["friendlyName"] {
		v := wd.FriendlyName
		patch.FriendlyName = &v
	}

	if keys["description"] {
		v := wd.Description
		patch.Description = &v
	}

	if keys["defaultTableExpirationMs"] {
		v := int64(wd.DefaultTableExpirationMs)
		patch.DefaultTableExpirationMs = &v
	}

	if keys["location"] {
		v := wd.Location
		patch.Location = &v
	}

	if keys["access"] {
		patch.Access = accessFromWire(wd.Access)
		patch.AccessSet = true
	}

	return patch, true
}

// datasetList is the datasets.list response envelope.
type datasetList struct {
	Kind          string             `json:"kind"`
	Etag          string             `json:"etag,omitempty"`
	NextPageToken string             `json:"nextPageToken,omitempty"`
	Datasets      []datasetListEntry `json:"datasets,omitempty"`
}

// datasetListEntry is one datasets.list item (a projection of the resource).
type datasetListEntry struct {
	Kind             string            `json:"kind"`
	ID               string            `json:"id"`
	DatasetReference *wireDatasetRef   `json:"datasetReference,omitempty"`
	FriendlyName     string            `json:"friendlyName,omitempty"`
	Labels           map[string]string `json:"labels,omitempty"`
	Location         string            `json:"location,omitempty"`
}

// tableList is the tables.list response envelope.
type tableList struct {
	Kind          string           `json:"kind"`
	Etag          string           `json:"etag,omitempty"`
	NextPageToken string           `json:"nextPageToken,omitempty"`
	Tables        []tableListEntry `json:"tables,omitempty"`
	// TotalItems is the number of tables in the dataset.
	TotalItems int `json:"totalItems"`
}

// tableListEntry is one tables.list item (a projection of the resource).
type tableListEntry struct {
	Kind             string                `json:"kind"`
	ID               string                `json:"id"`
	TableReference   *wireTableRef         `json:"tableReference,omitempty"`
	FriendlyName     string                `json:"friendlyName,omitempty"`
	Labels           map[string]string     `json:"labels,omitempty"`
	Type             string                `json:"type,omitempty"`
	TimePartitioning *wireTimePartitioning `json:"timePartitioning,omitempty"`
	Clustering       *wireClustering       `json:"clustering,omitempty"`
	View             *wireView             `json:"view,omitempty"`
	CreationTime     string                `json:"creationTime,omitempty"`
	ExpirationTime   string                `json:"expirationTime,omitempty"`
}
