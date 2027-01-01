package timestreamwrite

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/timestreamwrite/driver"
)

// registerRecordRoutes wires the ingest and batch load operations.
func (h *Handler) registerRecordRoutes() {
	h.routes["WriteRecords"] = h.writeRecords
	h.routes["CreateBatchLoadTask"] = h.createBatchLoadTask
	h.routes["DescribeBatchLoadTask"] = h.describeBatchLoadTask
	h.routes["ListBatchLoadTasks"] = h.listBatchLoadTasks
	h.routes["ResumeBatchLoadTask"] = h.resumeBatchLoadTask
}

type dimensionJSON struct {
	Name               string `json:"Name"`
	Value              string `json:"Value"`
	DimensionValueType string `json:"DimensionValueType,omitempty"`
}

type measureValueJSON struct {
	Name  string `json:"Name"`
	Type  string `json:"Type"`
	Value string `json:"Value"`
}

type recordJSON struct {
	Dimensions       []dimensionJSON    `json:"Dimensions"`
	MeasureName      string             `json:"MeasureName"`
	MeasureValue     string             `json:"MeasureValue"`
	MeasureValueType string             `json:"MeasureValueType"`
	MeasureValues    []measureValueJSON `json:"MeasureValues"`
	Time             string             `json:"Time"`
	TimeUnit         string             `json:"TimeUnit"`
	Version          *int64             `json:"Version"`
}

func (r *recordJSON) toDriver() driver.Record {
	out := driver.Record{
		MeasureName: r.MeasureName, MeasureValue: r.MeasureValue, MeasureValueType: r.MeasureValueType,
		Time: r.Time, TimeUnit: r.TimeUnit, Version: r.Version,
	}

	for _, d := range r.Dimensions {
		out.Dimensions = append(out.Dimensions, driver.Dimension(d))
	}

	for _, v := range r.MeasureValues {
		out.MeasureValues = append(out.MeasureValues, driver.MeasureValue(v))
	}

	return out
}

type writeRecordsRequest struct {
	DatabaseName     string       `json:"DatabaseName"`
	TableName        string       `json:"TableName"`
	CommonAttributes *recordJSON  `json:"CommonAttributes"`
	Records          []recordJSON `json:"Records"`
}

type recordsIngestedJSON struct {
	MemoryStore   int32 `json:"MemoryStore"`
	MagneticStore int32 `json:"MagneticStore"`
	Total         int32 `json:"Total"`
}

type writeRecordsResponse struct {
	RecordsIngested recordsIngestedJSON `json:"RecordsIngested"`
}

func (h *Handler) writeRecords(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *writeRecordsRequest) (any, error) {
		in := &driver.WriteRecordsInput{DatabaseName: req.DatabaseName, TableName: req.TableName}

		if req.CommonAttributes != nil {
			c := req.CommonAttributes.toDriver()
			in.CommonAttributes = &c
		}

		for i := range req.Records {
			in.Records = append(in.Records, req.Records[i].toDriver())
		}

		got, err := h.timestream.WriteRecords(ctx, in)
		if err != nil {
			return nil, err
		}

		return writeRecordsResponse{RecordsIngested: recordsIngestedJSON{
			MemoryStore: got.MemoryStore, MagneticStore: got.MagneticStore, Total: got.Total,
		}}, nil
	})
}

type rejectedRecordJSON struct {
	RecordIndex     int32  `json:"RecordIndex"`
	Reason          string `json:"Reason"`
	ExistingVersion *int64 `json:"ExistingVersion,omitempty"`
}

func rejectedToWire(recs []driver.RejectedRecord) []rejectedRecordJSON {
	out := make([]rejectedRecordJSON, 0, len(recs))
	for _, r := range recs {
		out = append(out, rejectedRecordJSON(r))
	}

	return out
}
