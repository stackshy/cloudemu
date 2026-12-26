package eventarc

import (
	"encoding/json"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/gcp/opmeta"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// The Any type URLs of an Eventarc operation. A gapic Wait unpacks the
// response by its type.
const (
	typeURLPrefix  = "type.googleapis.com/google.cloud.eventarc.v1."
	triggerTypeURL = typeURLPrefix + "Trigger"
	opMetaTypeURL  = typeURLPrefix + "OperationMetadata"
)

// OperationRenderer renders the messages of an Eventarc operation. The
// response is the trigger or resource it worked on, also for a delete.
type OperationRenderer struct{}

// RenderOperationResult implements gcprest.ResultRenderer. The collection in
// the target's name says which driver type the record's Result is.
func (OperationRenderer) RenderOperationResult(op *opdriver.Operation) (response, metadata json.RawMessage, err error) {
	rt, _ := parseRoute("/v1/" + op.Target)

	if rt.collection == triggersSeg {
		var rule ebdriver.Rule

		err = json.Unmarshal(op.Result, &rule)
		if err != nil {
			return nil, nil, err
		}

		response, err = gcprest.TypedAny(toTriggerJSON(rt.project, rt.location, &rule), triggerTypeURL)
	} else {
		var res ebdriver.EventarcResource

		err = json.Unmarshal(op.Result, &res)
		if err != nil {
			return nil, nil, err
		}

		response, err = gcprest.TypedAny(resourceJSON(&res), resourceTypeURL(rt.collection))
	}

	return response, operationMetadata(op), err
}

func resourceTypeURL(collection string) string {
	typ, _ := resourceTypeOf(collection)

	return typeURLPrefix + typ.message
}

func operationMetadata(op *opdriver.Operation) json.RawMessage {
	return opmeta.Metadata(opMetaTypeURL, op.Ended, op.Target, op.Type)
}

// writeTriggerOp answers a finished trigger call with its operation, which
// carries the trigger.
func writeTriggerOp(w http.ResponseWriter, r *http.Request, rt *route, rule *ebdriver.Rule) {
	opmeta.WriteRecorded(w, r, opmeta.Response(toTriggerJSON(rt.project, rt.location, rule), triggerTypeURL), operationMetadata)
}

// writeResourceOp is writeTriggerOp for the other collections.
func writeResourceOp(w http.ResponseWriter, r *http.Request, res *ebdriver.EventarcResource) {
	opmeta.WriteRecorded(w, r, opmeta.Response(resourceJSON(res), resourceTypeURL(res.Ref.Kind)), operationMetadata)
}
