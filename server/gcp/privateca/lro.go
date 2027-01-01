package privateca

import (
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	pcadriver "github.com/stackshy/cloudemu/v2/services/privateca/driver"
)

const opMetaTypeURL = "type.googleapis.com/google.cloud.security.privateca.v1.OperationMetadata"

// RenderOperationResult implements gcprest.ResultRenderer for a poll of a
// Certificate Authority Service operation: the resource as the call left it
// (including the soft-deleted CertificateAuthority), google.protobuf.Empty after
// other deletes, and the OperationMetadata.
func (*Handler) RenderOperationResult(op *opdriver.Operation) (response, metadata json.RawMessage, err error) {
	metadata = gcprest.OperationMetadata(opMetaTypeURL, op.Created, op.Target, op.Type)

	if op.Result == nil {
		return gcprest.EmptyAny(), metadata, nil
	}

	var res pcadriver.Resource

	err = json.Unmarshal(op.Result, &res)
	if err != nil {
		return nil, nil, err
	}

	rt, _ := parseRoute("/v1/" + op.Target)
	m := metas()[rt.coll]

	raw, err := m.toResourceJSON(&res)
	if err != nil {
		return nil, nil, err
	}

	return m.responseAny(raw), metadata, nil
}
