package driver

import (
	"context"
	"strconv"
	"strings"
)

// LayerContents reads back the zip a layer version was published with.
// It is an optional capability that only AWS Lambda has.
type LayerContents interface {
	// GetLayerVersionContent returns a copy of the zip of a layer version.
	// It is empty when the state was restored from a snapshot without bodies.
	// An unknown version is a NotFound error.
	GetLayerVersionContent(ctx context.Context, name string, version int) ([]byte, error)
}

// ParseLayerVersionARN splits a layer version ARN,
// arn:aws:lambda:<region>:<account>:layer:<name>:<version>, into the layer
// name and the version number.
func ParseLayerVersionARN(arn string) (name string, version int, ok bool) {
	_, rest, ok := strings.Cut(arn, ":layer:")
	if !ok {
		return "", 0, false
	}

	i := strings.LastIndex(rest, ":")
	if i < 0 {
		return "", 0, false
	}

	version, err := strconv.Atoi(rest[i+1:])
	if err != nil {
		return "", 0, false
	}

	return rest[:i], version, true
}
