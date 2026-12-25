package pubsub_test

import (
	"encoding/base64"
	"net/http"
	"strings"
	"testing"

	pubsubv1 "google.golang.org/api/pubsub/v1"
)

const (
	avroRecordDef = `{"type":"record","name":"R","fields":[{"name":"a","type":"string"}]}`
	protoDef      = `syntax = "proto3"; message M { string a = 1; }`
)

// TestSDKPubSubValidateMessage guards schemas.validateMessage against a stored
// schema, one of its revisions and an ad-hoc schema.
func TestSDKPubSubValidateMessage(t *testing.T) {
	const name = "projects/demo/schemas/checked"

	svc := newSDKService(t)

	first, err := svc.Projects.Schemas.Create("projects/demo",
		&pubsubv1.Schema{Type: "AVRO", Definition: `"int"`}).SchemaId("checked").Do()
	if err != nil {
		t.Fatalf("create schema: %v", err)
	}

	if _, err = svc.Projects.Schemas.Commit(name, &pubsubv1.CommitSchemaRequest{
		Schema: &pubsubv1.Schema{Name: name, Type: "AVRO", Definition: avroRecordDef},
	}).Do(); err != nil {
		t.Fatalf("commit: %v", err)
	}

	avro := &pubsubv1.Schema{Type: "AVRO", Definition: avroRecordDef}
	proto := &pubsubv1.Schema{Type: "PROTOCOL_BUFFER", Definition: protoDef}

	for _, tc := range []struct {
		what     string
		name     string
		schema   *pubsubv1.Schema
		encoding string
		message  string
		want     int
	}{
		{"current revision", name, nil, "JSON", `{"a":"x"}`, http.StatusOK},
		{"current revision, binary", name, nil, "BINARY", "\x02x", http.StatusOK},
		{"named revision", name + "@" + first.RevisionId, nil, "JSON", `7`, http.StatusOK},
		{"unspecified encoding is JSON", name, nil, "", `{"a":"x"}`, http.StatusOK},
		{"ad-hoc avro", "", avro, "JSON", `{"a":"x"}`, http.StatusOK},
		{"ad-hoc protobuf", "", proto, "JSON", `{"a":"x"}`, http.StatusOK},
		{"ad-hoc protobuf, binary", "", proto, "BINARY", "\x0a\x01x", http.StatusOK},
		{"empty protobuf message", "", proto, "BINARY", "", http.StatusOK},

		{"wrong type", name, nil, "JSON", `{"a":1}`, http.StatusBadRequest},
		{"wrong encoding", name, nil, "BINARY", `{"a":"x"}`, http.StatusBadRequest},
		{"wrong revision", name + "@" + first.RevisionId, nil, "JSON", `{"a":"x"}`, http.StatusBadRequest},
		{"empty message", name, nil, "JSON", "", http.StatusBadRequest},
		{"protobuf not an object", "", proto, "JSON", `"x"`, http.StatusBadRequest},
		{"protobuf null", "", proto, "JSON", `null`, http.StatusBadRequest},
		{"protobuf truncated", "", proto, "BINARY", "\x0a\x05x", http.StatusBadRequest},
		{"unknown encoding", name, nil, "XML", `{"a":"x"}`, http.StatusBadRequest},
		{"bad ad-hoc schema", "", &pubsubv1.Schema{Type: "AVRO", Definition: "{"}, "JSON", `{}`, http.StatusBadRequest},
		{"no schema", "", nil, "JSON", `{}`, http.StatusBadRequest},
		{"both schemas", name, avro, "JSON", `{"a":"x"}`, http.StatusBadRequest},

		{"missing schema", "projects/demo/schemas/nope", nil, "JSON", `{}`, http.StatusNotFound},
		{"missing revision", name + "@nope", nil, "JSON", `{}`, http.StatusNotFound},
		{"other project", "projects/other/schemas/checked", nil, "JSON", `{"a":"x"}`, http.StatusNotFound},
	} {
		_, err := svc.Projects.Schemas.ValidateMessage("projects/demo", &pubsubv1.ValidateMessageRequest{
			Name: tc.name, Schema: tc.schema, Encoding: tc.encoding,
			Message: base64.StdEncoding.EncodeToString([]byte(tc.message)),
		}).Do()
		if tc.want != http.StatusOK {
			requireStatus(t, err, tc.want, tc.what)
		} else if err != nil {
			t.Errorf("%s: %v", tc.what, err)
		}
	}
}

// TestValidateMessageWire guards the empty response body, the URL-safe base64
// gcloud sends, and the error for a message that is not base64.
func TestValidateMessageWire(t *testing.T) {
	srv := newServer(t)

	const path = "/v1/projects/" + project + "/schemas:validateMessage"

	// "\x04\xfb\xff" is the two-byte Avro bytes value 0xfb 0xff.
	raw := []byte("\x04\xfb\xff")
	body := func(message string) string {
		return `{"schema":{"type":"AVRO","definition":"\"bytes\""},"encoding":"BINARY","message":"` + message + `"}`
	}

	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.URLEncoding} {
		resp := doRequest(t, srv, http.MethodPost, path, body(enc.EncodeToString(raw)))
		if got := readBody(t, resp); resp.StatusCode != http.StatusOK || got != "{}" {
			t.Errorf("validate %s = %d %s, want 200 {}", enc.EncodeToString(raw), resp.StatusCode, got)
		}
	}

	resp := doRequest(t, srv, http.MethodPost, path, body("%%%"))
	if got := readBody(t, resp); resp.StatusCode != http.StatusBadRequest ||
		!strings.Contains(got, "INVALID_ARGUMENT") || !strings.Contains(got, "'message'") {
		t.Errorf("validate non-base64 = %d %s, want 400 INVALID_ARGUMENT naming message", resp.StatusCode, got)
	}

	if resp := doRequest(t, srv, http.MethodGet, path, ""); resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET validateMessage = %d, want 405", resp.StatusCode)
	}
}
