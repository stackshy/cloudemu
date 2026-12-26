// Package pubsubschema parses the Avro and protocol buffer schemas of Pub/Sub
// and matches messages against them.
package pubsubschema

import "strings"

// maxMessageBytes is the largest message Pub/Sub accepts, and so the largest
// fixed value one can carry.
const maxMessageBytes = 10 << 20

// Avro is a parsed Avro schema.
type Avro struct {
	root *avroType
}

// ParseAvro parses the definition of an Avro schema.
func ParseAvro(def string) (*Avro, error) {
	t, err := parseAvro(def)
	if err != nil {
		return nil, err
	}

	return &Avro{root: t}, nil
}

// Matches reports whether data is a value of the schema in the Avro binary
// encoding, or else in the Avro JSON encoding.
func (a *Avro) Matches(data []byte, binaryEncoded bool) bool {
	if binaryEncoded {
		return a.root.matchBinary(data)
	}

	return a.root.matchJSON(data)
}

// CamelCase converts a snake_case field path to lowerCamelCase.
func CamelCase(path string) string {
	parts := strings.Split(path, "_")
	for i := 1; i < len(parts); i++ {
		if parts[i] != "" {
			parts[i] = strings.ToUpper(parts[i][:1]) + parts[i][1:]
		}
	}

	return strings.Join(parts, "")
}
