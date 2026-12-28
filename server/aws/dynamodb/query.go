package dynamodb

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	"github.com/stackshy/cloudemu/v2/services/database/driver/expr"
)

// query handles Query (one partition of a table or an index).
func (h *Handler) query(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TableName                 string            `json:"TableName"`
		KeyConditionExpression    string            `json:"KeyConditionExpression"`
		FilterExpression          string            `json:"FilterExpression"`
		ProjectionExpression      string            `json:"ProjectionExpression"`
		ExpressionAttributeValues map[string]any    `json:"ExpressionAttributeValues"`
		ExpressionAttributeNames  map[string]string `json:"ExpressionAttributeNames"`
		Limit                     int               `json:"Limit"`
		ScanIndexForward          *bool             `json:"ScanIndexForward"`
		IndexName                 string            `json:"IndexName"`
		ExclusiveStartKey         map[string]any    `json:"ExclusiveStartKey"`
		ReturnConsumedCapacity    string            `json:"ReturnConsumedCapacity"`
		Select                    string            `json:"Select"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	if serr := validateSelect(req.Select, req.ProjectionExpression, req.IndexName); serr != nil {
		writeErr(w, serr)
		return
	}

	vals := fromWireItem(req.ExpressionAttributeValues)

	kc, err := parseKeyCondition(req.KeyConditionExpression, vals, req.ExpressionAttributeNames)
	if err != nil {
		writeErr(w, err)
		return
	}

	forward := true
	if req.ScanIndexForward != nil {
		forward = *req.ScanIndexForward
	}

	// Flow the raw FilterExpression (post key-condition) to the driver, which
	// parses and evaluates it with full grammar fidelity. The KeyCondition
	// path is unchanged.
	result, err := h.db.Query(r.Context(), dbdriver.QueryInput{
		Table:               req.TableName,
		IndexName:           req.IndexName,
		KeyCondition:        kc,
		FilterExpression:    req.FilterExpression,
		ExprNames:           req.ExpressionAttributeNames,
		ExprValues:          vals,
		Limit:               req.Limit,
		SortDescending:      !forward,
		ExclusiveStartKey:   fromWireItem(req.ExclusiveStartKey),
		ProjectionRequested: req.ProjectionExpression != "",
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

// readShape holds the request fields that shape a Query or Scan response.
type readShape struct {
	table      string
	sel        string
	projection string
	names      map[string]string
	capacity   string
}

// writeReadPage writes the page of items a Query or Scan read.
func writeReadPage(w http.ResponseWriter, result *dbdriver.QueryResult, shape *readShape) {
	paths, perr := expr.ParseProjection(shape.projection, shape.names)
	if perr != nil {
		writeErr(w, perr)
		return
	}

	items := make([]map[string]any, 0, len(result.Items))
	for _, item := range result.Items {
		items = append(items, toWireItem(expr.Project(item, paths)))
	}

	resp := map[string]any{
		"Items":        selectItems(shape.sel, items),
		"Count":        len(items),
		"ScannedCount": result.ScannedCount,
	}
	if result.LastEvaluatedKey != nil {
		resp["LastEvaluatedKey"] = toWireItem(result.LastEvaluatedKey)
	}

	addConsumedCapacity(resp, shape.capacity, shape.table)
	wire.WriteJSON(w, resp)
}
