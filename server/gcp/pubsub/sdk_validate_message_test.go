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

func TestSDKPubSubValidateProtobufFields(t *testing.T) {
	svc := newSDKService(t)
	schema := &pubsubv1.Schema{Type: "PROTOCOL_BUFFER", Definition: protoDef}
	stored, err := svc.Projects.Schemas.Create("projects/demo", schema).SchemaId("proto-check").Do()
	if err != nil {
		t.Fatalf("create schema: %v", err)
	}

	for _, source := range []string{"named", "inline"} {
		for _, tc := range []struct {
			what, encoding, data string
			valid                bool
		}{
			{"string", "JSON", `{"a":"hi"}`, true},
			{"string wire", "BINARY", "\x0a\x01x", true},
			{"number for string", "JSON", `{"a":123}`, false},
			{"unknown field", "JSON", `{"unknown":"x"}`, false},
			{"invalid UTF-8", "BINARY", "\x0a\x01\xff", false},
		} {
			t.Run(source+"/"+tc.what, func(t *testing.T) {
				req := &pubsubv1.ValidateMessageRequest{Encoding: tc.encoding, Message: base64.StdEncoding.EncodeToString([]byte(tc.data))}
				if source == "named" {
					req.Name = stored.Name
				} else {
					req.Schema = schema
				}

				_, err := svc.Projects.Schemas.ValidateMessage("projects/demo", req).Do()
				if !tc.valid {
					requireStatus(t, err, http.StatusBadRequest, tc.what)
				} else if err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestSDKPubSubValidateProtobufTypes(t *testing.T) {
	const nested = `syntax = "proto3";
		package example;
		option go_package = "example.org/pkg";
		message Outer {
			// The inner message uses both string and bytes.
			message Inner { string text = 1; bytes raw = 2; }
			enum State { OFF = 0; ON = 1; }
			repeated .example.Outer.Inner rows = 1;
			map<string, State> states = 2;
			oneof kind { bool flag = 3; int64 id = 4; }
			optional string extra_field = 5 [json_name = "custom"];
		}`
	const required = `syntax = 'proto2'; message Item { required int32 count = 1; }`
	const alias = `syntax = "proto3"; message M {
		enum E { option allow_alias = true; ZERO = 0; ONE = 1; UNO = 1; }
		E e = 1;
	}`
	const group = `syntax = "proto2"; message M {
		repeated group Result = 1 { required string url = 2; }
		oneof kind { group Extra = 3 { optional int32 n = 4; } }
	}`
	const escapes = `syntax = "proto2"; message M {
		optional string a = 1 [default = "it\'s"];
		optional string b = 2 [default = "who\?"];
		optional string c = 3 [default = 'say \"hi\"'];
	}`
	const nestedExtend = `syntax = "proto2"; message M {
		optional string a = 1;
		extensions 100 to 199;
		extend M {
			optional string b = 100;
		}
	}`
	svc := newSDKService(t)

	for _, tc := range []struct {
		what, definition, encoding, data string
		valid                            bool
	}{
		{"nested fields", nested, "JSON", `{"rows":[{"text":"x","raw":"/w=="}],"states":{"x":"ON"},"id":"42","custom":"ok"}`, true},
		{"nested bytes", nested, "BINARY", "\x0a\x03\x12\x01\xff", true},
		{"nested text", nested, "BINARY", "\x0a\x03\x0a\x01\xff", false},
		{"bad enum", nested, "JSON", `{"states":{"x":"OTHER"}}`, false},
		{"oneof", nested, "JSON", `{"flag":true,"id":1}`, false},
		{"required", required, "JSON", `{"count":1}`, true},
		{"missing required", required, "JSON", `{}`, false},
		{"missing required wire", required, "BINARY", "", false},
		{"enum alias", alias, "JSON", `{"e":"UNO"}`, true},
		{"enum number reused without allow_alias", strings.Replace(alias, "true", "false", 1), "JSON", `{"e":"UNO"}`, false},
		{"group", group, "JSON", `{"result":[{"url":"x"}],"extra":{"n":1}}`, true},
		{"group wire", group, "BINARY", "\x0b\x12\x01x\x0c", true},
		{"group missing required", group, "BINARY", "\x0b\x0c", false},
		{"proto2 string escapes", escapes, "JSON", `{"a":"x","b":"y","c":"z"}`, true},
		{"nested extend", nestedExtend, "JSON", `{"a":"x"}`, true},
		{"unclosed nested extend", `syntax = "proto2"; message M { extensions 100 to 199; extend M { optional string b = 100; }`, "JSON", `{}`, false},
		{"invalid schema", `syntax = "proto3"; message M { Missing a = 1; }`, "JSON", `{}`, false},
		{"missing brace", `message M {`, "JSON", `{}`, false},
	} {
		t.Run(tc.what, func(t *testing.T) {
			_, err := svc.Projects.Schemas.ValidateMessage("projects/demo", &pubsubv1.ValidateMessageRequest{
				Schema:   &pubsubv1.Schema{Type: "PROTOCOL_BUFFER", Definition: tc.definition},
				Encoding: tc.encoding, Message: base64.StdEncoding.EncodeToString([]byte(tc.data)),
			}).Do()
			if !tc.valid {
				requireStatus(t, err, http.StatusBadRequest, tc.what)
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestValidateMessagePadding(t *testing.T) {
	srv := newServer(t)
	const path = "/v1/projects/" + project + "/schemas:validateMessage"
	for _, message := range []string{"ImhpIg=====", "ImhpIg=", "ImhpIg==", "ImhpIg"} {
		body := `{"schema":{"type":"AVRO","definition":"\"string\""},"encoding":"JSON","message":"` + message + `"}`
		resp := doRequest(t, srv, http.MethodPost, path, body)
		got := readBody(t, resp)
		if message == "ImhpIg==" || message == "ImhpIg" {
			if resp.StatusCode != http.StatusOK || got != "{}" {
				t.Errorf("validate %q = %d %s, want 200 {}", message, resp.StatusCode, got)
			}
		} else if resp.StatusCode != http.StatusBadRequest || !strings.Contains(got, "INVALID_ARGUMENT") ||
			!strings.Contains(got, "'message'") || !strings.Contains(got, message) {
			t.Errorf("validate %q = %d %s, want 400 INVALID_ARGUMENT naming message and value", message, resp.StatusCode, got)
		}
	}
}
