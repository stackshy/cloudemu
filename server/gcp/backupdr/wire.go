package backupdr

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpenum"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	bdrdriver "github.com/stackshy/cloudemu/v2/services/backupdr/driver"
)

// emptyTypeURL is the Any type of a delete operation's response. The GAPIC
// client's DeleteBackupVaultOperation.Wait fails on a done operation with no
// response ("unsupported result type <nil>"), so every delete replays it.
const emptyTypeURL = "type.googleapis.com/google.protobuf.Empty"

// emptyResponse is google.protobuf.Empty wrapped as an Any.
//
//nolint:gochecknoglobals // immutable wire constant
var emptyResponse = json.RawMessage(`{"@type":"` + emptyTypeURL + `"}`)

// maxBodyBytes caps a decoded request body.
const maxBodyBytes = 8 << 20

// decimalBase formats the int64-as-string output fields.
const decimalBase = 10

// encryptionJSON mirrors backupdr/v1 EncryptionConfig.
type encryptionJSON struct {
	KmsKeyName string `json:"kmsKeyName,omitempty"`
}

// toConfig maps the decoded body onto a driver config for the given identity.
func (in *vaultJSON) toConfig(project, location, id string) *bdrdriver.BackupVaultConfig {
	cfg := &bdrdriver.BackupVaultConfig{
		Project:                                project,
		Location:                               location,
		ID:                                     id,
		Description:                            in.Description,
		Labels:                                 in.Labels,
		Annotations:                            in.Annotations,
		BackupMinimumEnforcedRetentionDuration: in.BackupMinimumEnforcedRetentionDuration,
		BackupRetentionInheritance:             in.BackupRetentionInheritance,
		EffectiveTime:                          in.EffectiveTime,
		AccessRestriction:                      in.AccessRestriction,
	}

	if in.EncryptionConfig != nil {
		cfg.EncryptionConfig = &bdrdriver.EncryptionConfig{KmsKeyName: in.EncryptionConfig.KmsKeyName}
	}

	return cfg
}

// vaultJSON is the backupdr/v1 BackupVault wire shape. backupCount and
// totalStoredBytes are int64 fields, which the JSON mapping renders as strings
// (the SDK decodes them with `json:",string"`); they and deletable are always
// emitted so a client sees "0"/true on an empty vault.
type vaultJSON struct {
	Name                                   string            `json:"name"`
	Description                            string            `json:"description,omitempty"`
	Labels                                 map[string]string `json:"labels,omitempty"`
	Annotations                            map[string]string `json:"annotations,omitempty"`
	BackupMinimumEnforcedRetentionDuration string            `json:"backupMinimumEnforcedRetentionDuration,omitempty"`
	BackupRetentionInheritance             string            `json:"backupRetentionInheritance,omitempty"`
	EffectiveTime                          string            `json:"effectiveTime,omitempty"`
	AccessRestriction                      string            `json:"accessRestriction,omitempty"`
	EncryptionConfig                       *encryptionJSON   `json:"encryptionConfig,omitempty"`
	State                                  string            `json:"state"`
	ServiceAccount                         string            `json:"serviceAccount"`
	UID                                    string            `json:"uid"`
	Etag                                   string            `json:"etag"`
	Deletable                              bool              `json:"deletable"`
	BackupCount                            string            `json:"backupCount"`
	TotalStoredBytes                       string            `json:"totalStoredBytes"`
	CreateTime                             string            `json:"createTime"`
	UpdateTime                             string            `json:"updateTime"`
}

// vaultAny is a vault wrapped as a google.protobuf.Any, the shape a completed
// operation's `response` carries.
type vaultAny struct {
	Type string `json:"@type"`
	vaultJSON
}

// listJSON is ListBackupVaultsResponse.
type listJSON struct {
	BackupVaults  []vaultJSON `json:"backupVaults"`
	NextPageToken string      `json:"nextPageToken,omitempty"`
}

// operationJSON mirrors google.longrunning.Operation. Mutating ops complete
// inline, so `done` is always true; `response` carries the result as an Any:
// the vault for create/patch, google.protobuf.Empty for delete. A validateOnly
// request mints no operation, so its name is empty.
type operationJSON struct {
	Name     string          `json:"name,omitempty"`
	Done     bool            `json:"done"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
	Response json.RawMessage `json:"response,omitempty"`
}

// decodeVault reads the request body once into the caller-settable fields.
func decodeVault(w http.ResponseWriter, r *http.Request) (*vaultJSON, bool) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "reading request body: "+err.Error()))
		return nil, false
	}

	// The gapic REST client sends enums as numbers; rewrite them to names so
	// the string fields below decode for every client.
	raw, err = parseBody(raw)
	if err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, err.Error()))
		return nil, false
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()

	in := &vaultJSON{}
	if err := dec.Decode(in); err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, err.Error()))
		return nil, false
	}
	return in, true
}

// toVaultJSON renders a driver vault as backupdr/v1 wire JSON.
func toVaultJSON(v *bdrdriver.BackupVault) vaultJSON {
	out := vaultJSON{
		Name:                                   resourceName(v.Project, v.Location, v.ID),
		Description:                            v.Description,
		Labels:                                 v.Labels,
		Annotations:                            v.Annotations,
		BackupMinimumEnforcedRetentionDuration: v.BackupMinimumEnforcedRetentionDuration,
		BackupRetentionInheritance:             v.BackupRetentionInheritance,
		EffectiveTime:                          v.EffectiveTime,
		AccessRestriction:                      v.AccessRestriction,
		State:                                  v.State,
		ServiceAccount:                         v.ServiceAccount,
		UID:                                    v.UID,
		Etag:                                   v.Etag,
		Deletable:                              v.Deletable(),
		BackupCount:                            strconv.FormatInt(v.BackupCount, decimalBase),
		TotalStoredBytes:                       strconv.FormatInt(v.TotalStoredBytes, decimalBase),
		CreateTime:                             formatTime(v.CreateTime),
		UpdateTime:                             formatTime(v.UpdateTime),
	}

	if v.EncryptionConfig != nil {
		out.EncryptionConfig = &encryptionJSON{KmsKeyName: v.EncryptionConfig.KmsKeyName}
	}

	return out
}

// writeVaultOperation writes a completed operation carrying the vault as its
// Any-typed response (create/patch).
func writeVaultOperation(w http.ResponseWriter, r *http.Request, op *bdrdriver.Operation, v *bdrdriver.BackupVault) {
	raw, err := json.Marshal(vaultAny{Type: vaultTypeURL, vaultJSON: toVaultJSON(v)})
	if err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.Internal, err.Error()))
		return
	}

	writeResponse(w, r, operationJSON{
		Name: op.Name, Done: true,
		Metadata: gcprest.OperationMetadata(opMetaTypeURL, op.CreateTime, op.TargetName, op.Type),
		Response: raw,
	})
}

// writeEmptyOperation writes a completed operation whose response is
// google.protobuf.Empty (delete, and polls with no vault to return).
func writeEmptyOperation(w http.ResponseWriter, r *http.Request, op *bdrdriver.Operation) {
	writeResponse(w, r, operationJSON{
		Name: op.Name, Done: true,
		Metadata: gcprest.OperationMetadata(opMetaTypeURL, op.CreateTime, op.TargetName, op.Type),
		Response: emptyResponse,
	})
}

// writeErr maps a driver error onto the Google JSON error envelope.
func writeErr(w http.ResponseWriter, err error) {
	gcprest.WriteCErr(w, err)
}

// formatTime renders t as RFC3339Nano; a zero time renders as the empty string.
func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}

	return t.UTC().Format(time.RFC3339Nano)
}

func writeResponse(w http.ResponseWriter, r *http.Request, v any) {
	fields := r.URL.Query().Get("fields")
	if fields == "" {
		gcprest.WriteJSON(w, http.StatusOK, v)
		return
	}

	raw, err := gcprest.FilterFields(v, fields)
	if err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.Internal, err.Error()))
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, json.RawMessage(raw))
}

// Translate only message fields. Label and annotation keys are user data.
// An empty body is an empty vault.
func parseBody(raw []byte) ([]byte, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return []byte("{}"), nil
	}

	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, err
	}

	for proto, name := range map[string]string{
		"backup_minimum_enforced_retention_duration": "backupMinimumEnforcedRetentionDuration",
		"backup_retention_inheritance":               "backupRetentionInheritance",
		"effective_time":                             "effectiveTime",
		"access_restriction":                         "accessRestriction",
		"encryption_config":                          "encryptionConfig",
		"create_time":                                "createTime",
		"update_time":                                "updateTime",
		"service_account":                            "serviceAccount",
		"backup_count":                               "backupCount",
		"total_stored_bytes":                         "totalStoredBytes",
	} {
		if value, ok := body[proto]; ok {
			body[name] = value
			delete(body, proto)
		}
	}

	if v, ok := body["encryptionConfig"]; ok {
		var enc map[string]json.RawMessage
		if err := json.Unmarshal(v, &enc); err != nil {
			return nil, err
		}

		if key, ok := enc["kms_key_name"]; ok {
			enc["kmsKeyName"] = key
			delete(enc, "kms_key_name")
			body["encryptionConfig"], _ = json.Marshal(enc)
		}
	}

	canonical, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}

	return gcpenum.Normalize(canonical, vaultEnums)
}
