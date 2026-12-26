package pubsub

import (
	"context"
	"encoding/base64"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/dynamicpb"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pubsubschema"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// validEncoding reports whether s is a message encoding. An unspecified one is
// treated as JSON.
func validEncoding(s string) bool {
	switch s {
	case "", "ENCODING_UNSPECIFIED", encodingJSON, encodingBinary:
		return true
	}

	return false
}

// ValidateSchemaMessage checks a message against a stored or an ad-hoc schema.
func (m *Mock) ValidateSchemaMessage(ctx context.Context, msg *driver.GCPSchemaMessage) error {
	if !validEncoding(msg.Encoding) {
		return cerrors.Newf(cerrors.InvalidArgument, "encoding must be JSON or BINARY, got %q", msg.Encoding)
	}

	s, err := m.messageSchema(ctx, msg)
	if err != nil {
		return err
	}

	data, err := decodeBytesField(msg.Message)
	if err != nil {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value at 'message' (TYPE_BYTES), Base64 decoding failed for %q", msg.Message)
	}

	return checkSchemaData(s, data, msg.Encoding == encodingBinary)
}

// messageSchema returns the schema a message is validated against.
func (m *Mock) messageSchema(ctx context.Context, msg *driver.GCPSchemaMessage) (*driver.GCPSchema, error) {
	switch {
	case msg.Name != "" && msg.Schema != nil:
		return nil, cerrors.New(cerrors.InvalidArgument, "only one of name and schema may be set")
	case msg.Schema != nil:
		return msg.Schema, m.ValidateSchema(msg.Schema.Type, msg.Schema.Definition)
	case msg.Name == "":
		return nil, cerrors.New(cerrors.InvalidArgument, "one of name and schema must be set")
	}

	s, ok := m.lookupSchema(m.nativeRefProject(ctx, msg.Name), shortName(msg.Name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "Schema not found: %s", msg.Name)
	}

	return s, nil
}

func checkSchemaData(s *driver.GCPSchema, data []byte, binaryEncoded bool) error {
	const failed = "Invalid data in message: Message failed schema validation."

	if s.Type == schemaTypeAvro {
		t, err := pubsubschema.ParseAvro(s.Definition)
		if err != nil || !t.Matches(data, binaryEncoded) {
			return cerrors.New(cerrors.InvalidArgument, failed)
		}

		return nil
	}

	desc, err := pubsubschema.ParseProto(s.Definition)
	if err != nil {
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid schema.definition: %v", err)
	}

	msg := dynamicpb.NewMessage(desc)
	if binaryEncoded {
		err = proto.Unmarshal(data, msg)
	} else {
		err = protojson.Unmarshal(data, msg)
	}

	if err != nil {
		return cerrors.Newf(cerrors.InvalidArgument, "%s %v", failed, err)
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
