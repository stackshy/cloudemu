package timestreamwrite

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/timestreamwrite/driver"
)

type csvConfigJSON struct {
	ColumnSeparator string `json:"ColumnSeparator,omitempty"`
	EscapeChar      string `json:"EscapeChar,omitempty"`
	NullValue       string `json:"NullValue,omitempty"`
	QuoteChar       string `json:"QuoteChar,omitempty"`
	TrimWhiteSpace  *bool  `json:"TrimWhiteSpace,omitempty"`
}

type dataSourceS3JSON struct {
	BucketName      string `json:"BucketName"`
	ObjectKeyPrefix string `json:"ObjectKeyPrefix,omitempty"`
}

type dataSourceJSON struct {
	DataFormat                string            `json:"DataFormat,omitempty"`
	DataSourceS3Configuration *dataSourceS3JSON `json:"DataSourceS3Configuration"`
	CsvConfiguration          *csvConfigJSON    `json:"CsvConfiguration,omitempty"`
}

type dimensionMappingJSON struct {
	SourceColumn      string `json:"SourceColumn"`
	DestinationColumn string `json:"DestinationColumn,omitempty"`
}

type attrMappingJSON struct {
	SourceColumn                    string `json:"SourceColumn"`
	TargetMultiMeasureAttributeName string `json:"TargetMultiMeasureAttributeName,omitempty"`
	MeasureValueType                string `json:"MeasureValueType,omitempty"`
}

type multiMappingsJSON struct {
	TargetMultiMeasureName        string            `json:"TargetMultiMeasureName,omitempty"`
	MultiMeasureAttributeMappings []attrMappingJSON `json:"MultiMeasureAttributeMappings"`
}

type mixedMappingJSON struct {
	MeasureName                   string            `json:"MeasureName"`
	SourceColumn                  string            `json:"SourceColumn,omitempty"`
	TargetMeasureName             string            `json:"TargetMeasureName,omitempty"`
	MeasureValueType              string            `json:"MeasureValueType"`
	MultiMeasureAttributeMappings []attrMappingJSON `json:"MultiMeasureAttributeMappings,omitempty"`
}

type dataModelJSON struct {
	TimeColumn           string                 `json:"TimeColumn"`
	TimeUnit             string                 `json:"TimeUnit,omitempty"`
	DimensionMappings    []dimensionMappingJSON `json:"DimensionMappings,omitempty"`
	MeasureNameColumn    string                 `json:"MeasureNameColumn,omitempty"`
	MultiMeasureMappings *multiMappingsJSON     `json:"MultiMeasureMappings,omitempty"`
	MixedMeasureMappings []mixedMappingJSON     `json:"MixedMeasureMappings,omitempty"`
}

type dataModelS3JSON struct {
	BucketName string `json:"BucketName"`
	ObjectKey  string `json:"ObjectKey"`
}

type dataModelConfigJSON struct {
	DataModel                *dataModelJSON   `json:"DataModel,omitempty"`
	DataModelS3Configuration *dataModelS3JSON `json:"DataModelS3Configuration,omitempty"`
}

type reportS3JSON struct {
	BucketName       string `json:"BucketName"`
	ObjectKeyPrefix  string `json:"ObjectKeyPrefix,omitempty"`
	EncryptionOption string `json:"EncryptionOption,omitempty"`
	KmsKeyID         string `json:"KmsKeyId,omitempty"`
}

type reportConfigJSON struct {
	ReportS3Configuration *reportS3JSON `json:"ReportS3Configuration"`
}

func attrsFromWire(in []attrMappingJSON) []driver.MultiMeasureAttributeMapping {
	out := make([]driver.MultiMeasureAttributeMapping, 0, len(in))
	for _, a := range in {
		out = append(out, driver.MultiMeasureAttributeMapping(a))
	}

	return out
}

func attrsToWire(in []driver.MultiMeasureAttributeMapping) []attrMappingJSON {
	out := make([]attrMappingJSON, 0, len(in))
	for _, a := range in {
		out = append(out, attrMappingJSON(a))
	}

	return out
}

func modelFromWire(m *dataModelJSON) *driver.DataModel {
	dm := &driver.DataModel{TimeColumn: m.TimeColumn, TimeUnit: m.TimeUnit, MeasureNameColumn: m.MeasureNameColumn}

	for _, d := range m.DimensionMappings {
		dm.DimensionMappings = append(dm.DimensionMappings, driver.DimensionMapping(d))
	}

	if mm := m.MultiMeasureMappings; mm != nil {
		dm.MultiMeasureMappings = &driver.MultiMeasureMappings{
			TargetMultiMeasureName:        mm.TargetMultiMeasureName,
			MultiMeasureAttributeMappings: attrsFromWire(mm.MultiMeasureAttributeMappings),
		}
	}

	for _, mx := range m.MixedMeasureMappings {
		dm.MixedMeasureMappings = append(dm.MixedMeasureMappings, driver.MixedMeasureMapping{
			MeasureName: mx.MeasureName, SourceColumn: mx.SourceColumn, TargetMeasureName: mx.TargetMeasureName,
			MeasureValueType:              mx.MeasureValueType,
			MultiMeasureAttributeMappings: attrsFromWire(mx.MultiMeasureAttributeMappings),
		})
	}

	return dm
}

func modelToWire(dm *driver.DataModel) *dataModelJSON {
	out := &dataModelJSON{TimeColumn: dm.TimeColumn, TimeUnit: dm.TimeUnit, MeasureNameColumn: dm.MeasureNameColumn}

	for _, d := range dm.DimensionMappings {
		out.DimensionMappings = append(out.DimensionMappings, dimensionMappingJSON(d))
	}

	if mm := dm.MultiMeasureMappings; mm != nil {
		out.MultiMeasureMappings = &multiMappingsJSON{
			TargetMultiMeasureName:        mm.TargetMultiMeasureName,
			MultiMeasureAttributeMappings: attrsToWire(mm.MultiMeasureAttributeMappings),
		}
	}

	for _, mx := range dm.MixedMeasureMappings {
		out.MixedMeasureMappings = append(out.MixedMeasureMappings, mixedMappingJSON{
			MeasureName: mx.MeasureName, SourceColumn: mx.SourceColumn, TargetMeasureName: mx.TargetMeasureName,
			MeasureValueType:              mx.MeasureValueType,
			MultiMeasureAttributeMappings: attrsToWire(mx.MultiMeasureAttributeMappings),
		})
	}

	return out
}

func dataSourceFromWire(ds *dataSourceJSON) driver.DataSourceConfiguration {
	out := driver.DataSourceConfiguration{DataFormat: ds.DataFormat}

	if s3 := ds.DataSourceS3Configuration; s3 != nil {
		out.BucketName, out.ObjectKeyPrefix = s3.BucketName, s3.ObjectKeyPrefix
	}

	if c := ds.CsvConfiguration; c != nil {
		cc := driver.CsvConfiguration(*c)
		out.Csv = &cc
	}

	return out
}

func dataSourceToWire(ds *driver.DataSourceConfiguration) dataSourceJSON {
	out := dataSourceJSON{
		DataFormat:                ds.DataFormat,
		DataSourceS3Configuration: &dataSourceS3JSON{BucketName: ds.BucketName, ObjectKeyPrefix: ds.ObjectKeyPrefix},
	}

	if ds.Csv != nil {
		c := csvConfigJSON(*ds.Csv)
		out.CsvConfiguration = &c
	}

	return out
}

func modelConfigToWire(c *driver.DataModelConfiguration) *dataModelConfigJSON {
	if c == nil {
		return nil
	}

	out := &dataModelConfigJSON{}

	if c.DataModel != nil {
		out.DataModel = modelToWire(c.DataModel)
	}

	if c.ModelBucket != "" || c.ModelObjectKey != "" {
		out.DataModelS3Configuration = &dataModelS3JSON{BucketName: c.ModelBucket, ObjectKey: c.ModelObjectKey}
	}

	return out
}

type createBatchLoadTaskRequest struct {
	ClientToken             string               `json:"ClientToken"`
	TargetDatabaseName      string               `json:"TargetDatabaseName"`
	TargetTableName         string               `json:"TargetTableName"`
	DataSourceConfiguration dataSourceJSON       `json:"DataSourceConfiguration"`
	DataModelConfiguration  *dataModelConfigJSON `json:"DataModelConfiguration"`
	ReportConfiguration     reportConfigJSON     `json:"ReportConfiguration"`
	RecordVersion           int64                `json:"RecordVersion"`
}

func (h *Handler) createBatchLoadTask(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *createBatchLoadTaskRequest) (any, error) {
		in := &driver.CreateBatchLoadTaskInput{
			ClientToken:        req.ClientToken,
			TargetDatabaseName: req.TargetDatabaseName,
			TargetTableName:    req.TargetTableName,
			DataSource:         dataSourceFromWire(&req.DataSourceConfiguration),
			RecordVersion:      req.RecordVersion,
		}

		if c := req.DataModelConfiguration; c != nil {
			in.DataModelConfiguration = &driver.DataModelConfiguration{}
			if c.DataModel != nil {
				in.DataModelConfiguration.DataModel = modelFromWire(c.DataModel)
			}

			if s3 := c.DataModelS3Configuration; s3 != nil {
				in.DataModelConfiguration.ModelBucket, in.DataModelConfiguration.ModelObjectKey = s3.BucketName, s3.ObjectKey
			}
		}

		if rs := req.ReportConfiguration.ReportS3Configuration; rs != nil {
			in.ReportConfiguration = driver.ReportConfiguration(*rs)
		}

		id, err := h.timestream.CreateBatchLoadTask(ctx, in)
		if err != nil {
			return nil, err
		}

		return map[string]string{"TaskId": id}, nil
	})
}

type taskIDRequest struct {
	TaskID string `json:"TaskId"`
}

type progressReportJSON struct {
	BytesMetered            int64 `json:"BytesMetered"`
	FileFailures            int64 `json:"FileFailures"`
	ParseFailures           int64 `json:"ParseFailures"`
	RecordIngestionFailures int64 `json:"RecordIngestionFailures"`
	RecordsIngested         int64 `json:"RecordsIngested"`
	RecordsProcessed        int64 `json:"RecordsProcessed"`
}

type taskDescriptionJSON struct {
	TaskID                  string               `json:"TaskId"`
	TaskStatus              string               `json:"TaskStatus"`
	ErrorMessage            string               `json:"ErrorMessage,omitempty"`
	TargetDatabaseName      string               `json:"TargetDatabaseName"`
	TargetTableName         string               `json:"TargetTableName"`
	DataSourceConfiguration dataSourceJSON       `json:"DataSourceConfiguration"`
	DataModelConfiguration  *dataModelConfigJSON `json:"DataModelConfiguration,omitempty"`
	ReportConfiguration     reportConfigJSON     `json:"ReportConfiguration"`
	RecordVersion           int64                `json:"RecordVersion"`
	ProgressReport          progressReportJSON   `json:"ProgressReport"`
	CreationTime            int64                `json:"CreationTime"`
	LastUpdatedTime         int64                `json:"LastUpdatedTime"`
	ResumableUntil          *int64               `json:"ResumableUntil,omitempty"`
}

func (h *Handler) describeBatchLoadTask(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *taskIDRequest) (any, error) {
		d, err := h.timestream.DescribeBatchLoadTask(ctx, req.TaskID)
		if err != nil {
			return nil, err
		}

		out := taskDescriptionJSON{
			TaskID: d.TaskID, TaskStatus: d.TaskStatus, ErrorMessage: d.ErrorMessage,
			TargetDatabaseName: d.TargetDatabaseName, TargetTableName: d.TargetTableName,
			DataSourceConfiguration: dataSourceToWire(&d.DataSource),
			DataModelConfiguration:  modelConfigToWire(d.DataModelConfiguration),
			ReportConfiguration: reportConfigJSON{ReportS3Configuration: &reportS3JSON{
				BucketName: d.ReportConfiguration.BucketName, ObjectKeyPrefix: d.ReportConfiguration.ObjectKeyPrefix,
				EncryptionOption: d.ReportConfiguration.EncryptionOption, KmsKeyID: d.ReportConfiguration.KmsKeyID,
			}},
			RecordVersion: d.RecordVersion,
			ProgressReport: progressReportJSON{
				BytesMetered: d.ProgressReport.BytesMetered, FileFailures: d.ProgressReport.FileFailures,
				ParseFailures: d.ProgressReport.ParseFailures, RecordIngestionFailures: d.ProgressReport.RecordIngestionFailures,
				RecordsIngested: d.ProgressReport.RecordsIngested, RecordsProcessed: d.ProgressReport.RecordsProcessed,
			},
			CreationTime:    epochSeconds(d.CreationTime),
			LastUpdatedTime: epochSeconds(d.LastUpdatedTime),
		}

		if d.ResumableUntil != nil {
			t := epochSeconds(*d.ResumableUntil)
			out.ResumableUntil = &t
		}

		return map[string]any{"BatchLoadTaskDescription": out}, nil
	})
}

type listBatchLoadTasksRequest struct {
	MaxResults int32  `json:"MaxResults"`
	NextToken  string `json:"NextToken"`
	TaskStatus string `json:"TaskStatus"`
}

type batchLoadTaskJSON struct {
	TaskID          string `json:"TaskId"`
	TaskStatus      string `json:"TaskStatus"`
	DatabaseName    string `json:"DatabaseName"`
	TableName       string `json:"TableName"`
	CreationTime    int64  `json:"CreationTime"`
	LastUpdatedTime int64  `json:"LastUpdatedTime"`
	ResumableUntil  *int64 `json:"ResumableUntil,omitempty"`
}

func (h *Handler) listBatchLoadTasks(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *listBatchLoadTasksRequest) (any, error) {
		tasks, next, err := h.timestream.ListBatchLoadTasks(ctx, req.TaskStatus, driver.Page{
			NextToken: req.NextToken, MaxResults: req.MaxResults,
		})
		if err != nil {
			return nil, err
		}

		items := make([]batchLoadTaskJSON, 0, len(tasks))

		for i := range tasks {
			t := &tasks[i]
			item := batchLoadTaskJSON{
				TaskID: t.TaskID, TaskStatus: t.TaskStatus, DatabaseName: t.DatabaseName, TableName: t.TableName,
				CreationTime: epochSeconds(t.CreationTime), LastUpdatedTime: epochSeconds(t.LastUpdatedTime),
			}

			if t.ResumableUntil != nil {
				u := epochSeconds(*t.ResumableUntil)
				item.ResumableUntil = &u
			}

			items = append(items, item)
		}

		resp := map[string]any{"BatchLoadTasks": items}
		if next != "" {
			resp["NextToken"] = next
		}

		return resp, nil
	})
}

func (h *Handler) resumeBatchLoadTask(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *taskIDRequest) (any, error) {
		if err := h.timestream.ResumeBatchLoadTask(ctx, req.TaskID); err != nil {
			return nil, err
		}

		return struct{}{}, nil
	})
}
