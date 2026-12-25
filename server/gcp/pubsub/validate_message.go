package pubsub

import (
	"encoding/base64"
	"net/http"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/dynamicpb"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
)

// validateMessageRequest is POST schemas:validateMessage. Exactly one of Name
// (a stored schema) and Schema (an ad-hoc one) is set.
type validateMessageRequest struct {
	Name     string  `json:"name"`
	Schema   *schema `json:"schema"`
	Message  string  `json:"message"` // base64
	Encoding string  `json:"encoding"`
}

func (h *Handler) validateMessage(w http.ResponseWriter, r *http.Request, project string) {
	var req validateMessageRequest
	if !decodeJSONLimit(w, r, &req, maxPublishBodyBytes) {
		return
	}

	if err := h.checkMessage(project, &req); err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{})
}

func (h *Handler) checkMessage(project string, req *validateMessageRequest) error {
	if !validEncoding(req.Encoding) {
		return invalidArg("encoding must be JSON or BINARY, got %q", req.Encoding)
	}

	s, err := h.schemaSpec(project, req)
	if err != nil {
		return err
	}

	data, err := decodeBytesField(req.Message)
	if err != nil {
		return invalidArg("Invalid value at 'message' (TYPE_BYTES), Base64 decoding failed for %q", req.Message)
	}

	return s.validateData(data, req.Encoding == encodingBinary)
}

// schemaSpec returns the schema a request validates against.
func (h *Handler) schemaSpec(project string, req *validateMessageRequest) (*schema, error) {
	switch {
	case req.Name != "" && req.Schema != nil:
		return nil, invalidArg("only one of name and schema may be set")
	case req.Schema != nil:
		if msg := validateSchemaBody(req.Schema); msg != "" {
			return nil, invalidArg("%s", msg)
		}

		return req.Schema, nil
	case req.Name == "":
		return nil, invalidArg("one of name and schema must be set")
	}

	if p := projectctx.FromPath(req.Name); p != "" {
		project = p
	}

	h.mu.RLock()
	defer h.mu.RUnlock()

	id, st, idx, ok := h.lookupRevision(project, shortName(req.Name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "Schema not found: %s", req.Name)
	}

	s := schemaJSON(project, id, &st.revisions[idx], true)

	return &s, nil
}

func (s *schema) validateData(data []byte, binaryEncoded bool) error {
	const failed = "Invalid data in message: Message failed schema validation."

	if s.Type == schemaTypeAvro {
		t, err := parseAvro(s.Definition)
		if err != nil || !conforms([]*avroType{t}, data, binaryEncoded) {
			return invalidArg(failed)
		}

		return nil
	}

	desc, err := parseProto(s.Definition)
	if err != nil {
		return invalidArg("Invalid schema.definition: %v", err)
	}

	msg := dynamicpb.NewMessage(desc)
	if binaryEncoded {
		err = proto.Unmarshal(data, msg)
	} else {
		err = protojson.Unmarshal(data, msg)
	}

	if err != nil {
		return invalidArg("%s %v", failed, err)
	}

	return nil
}

// decodeBytesField decodes a protobuf JSON bytes field, which may use the
// standard or the URL-safe base64 alphabet, with or without padding.
func decodeBytesField(s string) ([]byte, error) {
	enc := base64.StdEncoding
	if strings.ContainsAny(s, "-_") {
		enc = base64.URLEncoding
	}

	if !strings.HasSuffix(s, "=") {
		enc = enc.WithPadding(base64.NoPadding)
	}

	return enc.DecodeString(s)
}
