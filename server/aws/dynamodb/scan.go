package dynamodb

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

// scan handles Scan (full-table read with optional filters).
func (h *Handler) scan(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TableName                 string            `json:"TableName"`
		IndexName                 string            `json:"IndexName"`
		FilterExpression          string            `json:"FilterExpression"`
		ProjectionExpression      string            `json:"ProjectionExpression"`
		ExpressionAttributeValues map[string]any    `json:"ExpressionAttributeValues"`
		ExpressionAttributeNames  map[string]string `json:"ExpressionAttributeNames"`
		Limit                     int               `json:"Limit"`
		ExclusiveStartKey         map[string]any    `json:"ExclusiveStartKey"`
		ReturnConsumedCapacity    string            `json:"ReturnConsumedCapacity"`
		Select                    string            `json:"Select"`
		Segment                   *int32            `json:"Segment"`
		TotalSegments             *int32            `json:"TotalSegments"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	if serr := validateSelect(req.Select, req.ProjectionExpression, req.IndexName); serr != nil {
		writeErr(w, serr)
		return
	}

	vals := fromWireItem(req.ExpressionAttributeValues)

	// Flow the raw FilterExpression to the driver, which parses and evaluates
	// it with full grammar fidelity.
	result, err := h.db.Scan(r.Context(), dbdriver.ScanInput{
		Table:               req.TableName,
		IndexName:           req.IndexName,
		FilterExpression:    req.FilterExpression,
		ExprNames:           req.ExpressionAttributeNames,
		ExprValues:          vals,
		Limit:               req.Limit,
		ExclusiveStartKey:   fromWireItem(req.ExclusiveStartKey),
		ProjectionRequested: req.ProjectionExpression != "",
		Segment:             req.Segment,
		TotalSegments:       req.TotalSegments,
	})
	if err != nil {
		h.writeIndexedReadErr(r.Context(), w, err, req.TableName, req.IndexName)
		return
	}

	writeReadPage(w, result, &readShape{
		table: req.TableName, sel: req.Select, projection: req.ProjectionExpression,
		names: req.ExpressionAttributeNames, capacity: req.ReturnConsumedCapacity,
	})
}
