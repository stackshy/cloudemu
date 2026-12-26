package alloydb

import (
	"encoding/json"
	"net/http"
	"path"

	"github.com/stackshy/cloudemu/v2/server/gcp/opmeta"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// AlloyDB Any type URLs a done operation carries.
const (
	clusterTypeURL  = "type.googleapis.com/google.cloud.alloydb.v1.Cluster"
	instanceTypeURL = "type.googleapis.com/google.cloud.alloydb.v1.Instance"
	backupTypeURL   = "type.googleapis.com/google.cloud.alloydb.v1.Backup"
	opMetaTypeURL   = "type.googleapis.com/google.cloud.alloydb.v1.OperationMetadata"
)

// OperationRenderer renders the messages of an AlloyDB operation.
type OperationRenderer struct{}

// RenderOperationResult implements gcprest.ResultRenderer. The collection in
// the target's name says which driver type the record's Result is.
func (OperationRenderer) RenderOperationResult(op *opdriver.Operation) (response, metadata json.RawMessage, err error) {
	switch kind := path.Base(path.Dir(op.Target)); {
	case op.Result == nil:
		response = opmeta.Empty()
	case kind == subInstances:
		response, err = renderResult(op, instanceTypeURL, func(r *rdsdriver.AlloyDBInstanceResult) any {
			return toWireInstance(&r.Instance, &r.Info)
		})
	case kind == collectionBackups:
		response, err = renderResult(op, backupTypeURL, func(s *rdsdriver.ClusterSnapshot) any {
			return toWireBackup(s, defaultBackupType)
		})
	default:
		response, err = renderResult(op, clusterTypeURL, func(r *rdsdriver.AlloyDBClusterResult) any {
			return toWireCluster(&r.Cluster, &r.Info)
		})
	}

	return response, operationMetadata(op), err
}

func renderResult[D any](op *opdriver.Operation, typeURL string, conv func(*D) any) (json.RawMessage, error) {
	var res D
	if err := json.Unmarshal(op.Result, &res); err != nil {
		return nil, err
	}

	return gcprest.TypedAny(conv(&res), typeURL)
}

func operationMetadata(op *opdriver.Operation) json.RawMessage {
	return opmeta.Metadata(opMetaTypeURL, op.Ended, op.Target, op.Type)
}

// writeDoneOp answers a finished call with its operation. res is the resource
// it carries, nil for a delete.
func writeDoneOp(w http.ResponseWriter, r *http.Request, res any, typeURL string) {
	response := opmeta.Empty()
	if res != nil {
		response = opmeta.Response(res, typeURL)
	}

	opmeta.WriteRecorded(w, r, response, operationMetadata)
}
