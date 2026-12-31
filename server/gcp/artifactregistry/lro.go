package artifactregistry

import (
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/server/gcp/lro"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// The Any type URLs of an Artifact Registry operation: a create carries the
// Repository, and the metadata message has no fields.
const (
	repositoryTypeURL = "type.googleapis.com/google.devtools.artifactregistry.v1.Repository"
	opMetaTypeURL     = "type.googleapis.com/google.devtools.artifactregistry.v1.OperationMetadata"
)

// OperationRenderer renders the messages of an Artifact Registry operation.
type OperationRenderer struct{}

// MissingMethods implements lro.MethodProvider: Artifact Registry's API has
// operations.cancel but not operations.delete.
func (OperationRenderer) MissingMethods() lro.Missing { return lro.NoDelete }

// RenderOperationResult implements gcprest.ResultRenderer. Only a repository
// create has a Result; the deletes answer google.protobuf.Empty.
func (OperationRenderer) RenderOperationResult(op *opdriver.Operation) (response, metadata json.RawMessage, err error) {
	metadata = operationMetadata(op)

	if op.Result == nil {
		return gcprest.EmptyAny(), metadata, nil
	}

	var repo crdriver.Repository

	err = json.Unmarshal(op.Result, &repo)
	if err != nil {
		return nil, nil, err
	}

	rt, _ := parseRoute("/v1/" + op.Target)
	response, err = gcprest.TypedAny(toRepositoryJSON(rt.project, rt.location, &repo, 0), repositoryTypeURL)

	return response, metadata, err
}

func operationMetadata(*opdriver.Operation) json.RawMessage {
	return gcprest.AnyOrNil(struct{}{}, opMetaTypeURL)
}
