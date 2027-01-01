package pubsub

import (
	"context"
	"encoding/base64"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/dynamicpb"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/avro"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// validEncoding reports whether s is a message encoding. An unspecified one is
// treated as JSON.
func validEncoding(s string) bool {
	switch s {
	case "", encodingUnspecified, encodingJSON, encodingBinary:
		return true
	}

	return false
}

// ValidateSchemaMessage checks a message against a stored or an ad-hoc schema.
func (m *Mock) ValidateSchemaMessage(ctx context.Context, msg *driver.PubSubSchemaMessage) error {
	if !validEncoding(msg.Encoding) {
		return invalidArg("encoding must be JSON or BINARY, got %q", msg.Encoding)
	}

	def, err := m.messageSchemaDef(ctx, msg)
	if err != nil {
		return err
	}

	data, err := decodeBytesField(msg.Message)
	if err != nil {
		return invalidArg("Invalid value at 'message' (TYPE_BYTES), Base64 decoding failed for %q", msg.Message)
	}

	return checkSchemaData(def, data, msg.Encoding == encodingBinary)
}

// messageSchemaDef returns the schema definition a message is validated against.
func (m *Mock) messageSchemaDef(ctx context.Context, msg *driver.PubSubSchemaMessage) (driver.PubSubSchemaDefinition, error) {
	switch {
	case msg.Name != "" && msg.Schema != nil:
		return driver.PubSubSchemaDefinition{}, invalidArg("only one of name and schema may be set")
	case msg.Schema != nil:
		return *msg.Schema, checkDefinition(*msg.Schema)
	case msg.Name == "":
		return driver.PubSubSchemaDefinition{}, invalidArg("one of name and schema must be set")
	}

	id, revID, _ := strings.Cut(msg.Name, "@")
	key := schemaKey(m.project(ctx), id)

	st, ok := m.schemas.Get(key)
	if !ok {
		return driver.PubSubSchemaDefinition{}, cerrors.Newf(cerrors.NotFound, "Schema not found: %s", msg.Name)
	}

	i := len(st.Revisions) - 1
	if revID != "" {
		i = st.find(revID)
	}

	if i < 0 {
		return driver.PubSubSchemaDefinition{}, cerrors.Newf(cerrors.NotFound, "Schema not found: %s", msg.Name)
	}

	rev := &st.Revisions[i]

	return driver.PubSubSchemaDefinition{Type: rev.Type, Definition: rev.Definition}, nil
}

func checkSchemaData(def driver.PubSubSchemaDefinition, data []byte, binaryEncoded bool) error {
	const failed = "Invalid data in message: Message failed schema validation."

	if def.Type == driver.PubSubSchemaAvro {
		s, err := avro.Parse(def.Definition)
		if err != nil || !matchAvro(s, data, binaryEncoded) {
			return invalidArg("%s", failed)
		}

		return nil
	}

	desc, err := parseProto(def.Definition)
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

func matchAvro(s *avro.Schema, data []byte, binaryEncoded bool) bool {
	if binaryEncoded {
		return s.MatchBinary(data)
	}

	return s.MatchJSON(data)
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
