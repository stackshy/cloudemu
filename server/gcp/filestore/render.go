package filestore

import (
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/server/gcp/opmeta"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/services/filestore/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// Filestore Any type URLs an operation carries.
const (
	instanceTypeURL = "type.googleapis.com/google.cloud.filestore.v1.Instance"
	opMetaTypeURL   = "type.googleapis.com/google.cloud.common.OperationMetadata"
)

// OperationRenderer renders the messages of a Filestore operation: the
// instance (empty for a delete) and the OperationMetadata.
type OperationRenderer struct{}

// RenderOperationResult implements gcprest.ResultRenderer.
func (OperationRenderer) RenderOperationResult(op *opdriver.Operation) (response, metadata json.RawMessage, err error) {
	metadata = opmeta.Metadata(opMetaTypeURL, op.Created, op.Target, op.Type)

	if op.Result == nil {
		return opmeta.Empty(), metadata, nil
	}

	var inst driver.Instance

	err = json.Unmarshal(op.Result, &inst)
	if err != nil {
		return nil, nil, err
	}

	response, err = gcprest.TypedAny(toJSON(&inst), instanceTypeURL)

	return response, metadata, err
}

func toJSON(m *driver.Instance) instanceJSON {
	out := instanceJSON{
		Name:        m.Name,
		Description: m.Description,
		State:       m.State,
		CreateTime:  rfc3339(m.CreateTime),
		Tier:        m.Tier,
		Labels:      m.Labels,
		Etag:        m.Etag,
		KmsKeyName:  m.KMSKeyName,
	}

	for i := range m.FileShares {
		out.FileShares = append(out.FileShares, fileShareToJSON(&m.FileShares[i]))
	}

	for i := range m.Networks {
		out.Networks = append(out.Networks, networkToJSON(&m.Networks[i]))
	}

	return out
}

func fileShareToJSON(fs *driver.FileShare) fileShareJSON {
	out := fileShareJSON{
		Name:         fs.Name,
		CapacityGb:   jsonInt64(fs.CapacityGb),
		SourceBackup: fs.SourceBackup,
	}

	for i := range fs.NFSExportOptions {
		o := &fs.NFSExportOptions[i]
		out.NfsExportOptions = append(out.NfsExportOptions, nfsExportJSON{
			IPRanges:   o.IPRanges,
			Network:    o.Network,
			AccessMode: o.AccessMode,
			SquashMode: o.SquashMode,
			AnonUID:    jsonInt64(o.AnonUID),
			AnonGID:    jsonInt64(o.AnonGID),
		})
	}

	return out
}

func networkToJSON(n *driver.Network) networkJSON {
	return networkJSON{
		Network:         n.Network,
		Modes:           n.Modes,
		ReservedIPRange: n.ReservedIPRange,
		IPAddresses:     n.IPAddresses,
		ConnectMode:     n.ConnectMode,
	}
}
