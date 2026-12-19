package transfer

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/transfer/driver"
)

type s3FileLocationJSON struct {
	Bucket string `json:"Bucket,omitempty"`
	Key    string `json:"Key,omitempty"`
}

type efsFileLocationJSON struct {
	FileSystemID string `json:"FileSystemId,omitempty"`
	Path         string `json:"Path,omitempty"`
}

type fileLocationJSON struct {
	S3FileLocation  *s3FileLocationJSON  `json:"S3FileLocation,omitempty"`
	EfsFileLocation *efsFileLocationJSON `json:"EfsFileLocation,omitempty"`
}

type copyStepJSON struct {
	Name                    string            `json:"Name,omitempty"`
	DestinationFileLocation *fileLocationJSON `json:"DestinationFileLocation,omitempty"`
	OverwriteExisting       string            `json:"OverwriteExisting,omitempty"`
	SourceFileLocation      string            `json:"SourceFileLocation,omitempty"`
}

type customStepJSON struct {
	Name               string `json:"Name,omitempty"`
	SourceFileLocation string `json:"SourceFileLocation,omitempty"`
	Target             string `json:"Target,omitempty"`
	TimeoutSeconds     *int32 `json:"TimeoutSeconds,omitempty"`
}

type decryptStepJSON struct {
	Name                    string            `json:"Name,omitempty"`
	DestinationFileLocation *fileLocationJSON `json:"DestinationFileLocation,omitempty"`
	OverwriteExisting       string            `json:"OverwriteExisting,omitempty"`
	SourceFileLocation      string            `json:"SourceFileLocation,omitempty"`
	Type                    string            `json:"Type,omitempty"`
}

type deleteStepJSON struct {
	Name               string `json:"Name,omitempty"`
	SourceFileLocation string `json:"SourceFileLocation,omitempty"`
}

type tagStepJSON struct {
	Name               string    `json:"Name,omitempty"`
	SourceFileLocation string    `json:"SourceFileLocation,omitempty"`
	Tags               []tagJSON `json:"Tags,omitempty"`
}

type workflowStepJSON struct {
	Type               string           `json:"Type,omitempty"`
	CopyStepDetails    *copyStepJSON    `json:"CopyStepDetails,omitempty"`
	CustomStepDetails  *customStepJSON  `json:"CustomStepDetails,omitempty"`
	DecryptStepDetails *decryptStepJSON `json:"DecryptStepDetails,omitempty"`
	DeleteStepDetails  *deleteStepJSON  `json:"DeleteStepDetails,omitempty"`
	TagStepDetails     *tagStepJSON     `json:"TagStepDetails,omitempty"`
}

type workflowDetailJSON struct {
	WorkflowID    string `json:"WorkflowId"`
	ExecutionRole string `json:"ExecutionRole"`
}

type workflowDetailsJSON struct {
	OnUpload        []workflowDetailJSON `json:"OnUpload"`
	OnPartialUpload []workflowDetailJSON `json:"OnPartialUpload,omitempty"`
}

func fileLocationFromWire(in *fileLocationJSON) *driver.InputFileLocation {
	if in == nil {
		return nil
	}

	out := &driver.InputFileLocation{}
	if in.S3FileLocation != nil {
		out.S3 = &driver.S3FileLocation{Bucket: in.S3FileLocation.Bucket, Key: in.S3FileLocation.Key}
	}

	if in.EfsFileLocation != nil {
		out.EFS = &driver.EFSFileLocation{FileSystemID: in.EfsFileLocation.FileSystemID, Path: in.EfsFileLocation.Path}
	}

	return out
}

func fileLocationToWire(in *driver.InputFileLocation) *fileLocationJSON {
	if in == nil {
		return nil
	}

	out := &fileLocationJSON{}
	if in.S3 != nil {
		out.S3FileLocation = &s3FileLocationJSON{Bucket: in.S3.Bucket, Key: in.S3.Key}
	}

	if in.EFS != nil {
		out.EfsFileLocation = &efsFileLocationJSON{FileSystemID: in.EFS.FileSystemID, Path: in.EFS.Path}
	}

	return out
}

func stepFromWire(in *workflowStepJSON) driver.WorkflowStep {
	out := driver.WorkflowStep{Type: in.Type}

	if c := in.CopyStepDetails; c != nil {
		out.Copy = &driver.CopyStepDetails{
			Name: c.Name, DestinationFileLocation: fileLocationFromWire(c.DestinationFileLocation),
			OverwriteExisting: c.OverwriteExisting, SourceFileLocation: c.SourceFileLocation,
		}
	}

	if c := in.CustomStepDetails; c != nil {
		out.Custom = &driver.CustomStepDetails{
			Name: c.Name, SourceFileLocation: c.SourceFileLocation, Target: c.Target, TimeoutSeconds: c.TimeoutSeconds,
		}
	}

	if d := in.DecryptStepDetails; d != nil {
		out.Decrypt = &driver.DecryptStepDetails{
			Name: d.Name, DestinationFileLocation: fileLocationFromWire(d.DestinationFileLocation),
			OverwriteExisting: d.OverwriteExisting, SourceFileLocation: d.SourceFileLocation, Type: d.Type,
		}
	}

	if d := in.DeleteStepDetails; d != nil {
		out.Delete = &driver.DeleteStepDetails{Name: d.Name, SourceFileLocation: d.SourceFileLocation}
	}

	if t := in.TagStepDetails; t != nil {
		out.Tag = &driver.TagStepDetails{Name: t.Name, SourceFileLocation: t.SourceFileLocation, Tags: tagsToMap(t.Tags)}
	}

	return out
}

func stepToWire(in *driver.WorkflowStep) workflowStepJSON {
	out := workflowStepJSON{Type: in.Type}

	if c := in.Copy; c != nil {
		out.CopyStepDetails = &copyStepJSON{
			Name: c.Name, DestinationFileLocation: fileLocationToWire(c.DestinationFileLocation),
			OverwriteExisting: c.OverwriteExisting, SourceFileLocation: c.SourceFileLocation,
		}
	}

	if c := in.Custom; c != nil {
		out.CustomStepDetails = &customStepJSON{
			Name: c.Name, SourceFileLocation: c.SourceFileLocation, Target: c.Target, TimeoutSeconds: c.TimeoutSeconds,
		}
	}

	if d := in.Decrypt; d != nil {
		out.DecryptStepDetails = &decryptStepJSON{
			Name: d.Name, DestinationFileLocation: fileLocationToWire(d.DestinationFileLocation),
			OverwriteExisting: d.OverwriteExisting, SourceFileLocation: d.SourceFileLocation, Type: d.Type,
		}
	}

	if d := in.Delete; d != nil {
		out.DeleteStepDetails = &deleteStepJSON{Name: d.Name, SourceFileLocation: d.SourceFileLocation}
	}

	if t := in.Tag; t != nil {
		out.TagStepDetails = &tagStepJSON{Name: t.Name, SourceFileLocation: t.SourceFileLocation, Tags: mapToTags(t.Tags)}
	}

	return out
}

func stepsFromWire(in []workflowStepJSON) []driver.WorkflowStep {
	if in == nil {
		return nil
	}

	out := make([]driver.WorkflowStep, 0, len(in))
	for i := range in {
		out = append(out, stepFromWire(&in[i]))
	}

	return out
}

func stepsToWire(in []driver.WorkflowStep) []workflowStepJSON {
	out := make([]workflowStepJSON, 0, len(in))
	for i := range in {
		out = append(out, stepToWire(&in[i]))
	}

	return out
}

func workflowDetailsFromWire(in *workflowDetailsJSON) *driver.WorkflowDetails {
	if in == nil {
		return nil
	}

	conv := func(l []workflowDetailJSON) []driver.WorkflowDetail {
		out := make([]driver.WorkflowDetail, 0, len(l))
		for _, d := range l {
			out = append(out, driver.WorkflowDetail{WorkflowID: d.WorkflowID, ExecutionRole: d.ExecutionRole})
		}

		return out
	}

	return &driver.WorkflowDetails{OnUpload: conv(in.OnUpload), OnPartialUpload: conv(in.OnPartialUpload)}
}

func workflowDetailsToWire(in *driver.WorkflowDetails) *workflowDetailsJSON {
	if in == nil {
		return nil
	}

	conv := func(l []driver.WorkflowDetail) []workflowDetailJSON {
		out := make([]workflowDetailJSON, 0, len(l))
		for _, d := range l {
			out = append(out, workflowDetailJSON{WorkflowID: d.WorkflowID, ExecutionRole: d.ExecutionRole})
		}

		return out
	}

	return &workflowDetailsJSON{OnUpload: conv(in.OnUpload), OnPartialUpload: conv(in.OnPartialUpload)}
}

type createWorkflowRequest struct {
	Description               string             `json:"Description"`
	Steps                     []workflowStepJSON `json:"Steps"`
	OnExceptionSteps          []workflowStepJSON `json:"OnExceptionSteps"`
	StructuredLogDestinations []string           `json:"StructuredLogDestinations"`
	Tags                      []tagJSON          `json:"Tags"`
}

type workflowIDResponse struct {
	WorkflowID string `json:"WorkflowId"`
}

func (h *Handler) createWorkflow(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *createWorkflowRequest) (any, error) {
		id, err := h.transfer.CreateWorkflow(ctx, driver.Workflow{
			Description:               req.Description,
			Steps:                     stepsFromWire(req.Steps),
			OnExceptionSteps:          stepsFromWire(req.OnExceptionSteps),
			StructuredLogDestinations: req.StructuredLogDestinations,
			Tags:                      tagsToMap(req.Tags),
		})
		if err != nil {
			return nil, err
		}

		return workflowIDResponse{WorkflowID: id}, nil
	})
}

type workflowIDRequest struct {
	WorkflowID string `json:"WorkflowId"`
}

type describedWorkflowJSON struct {
	Arn                       string             `json:"Arn"`
	WorkflowID                string             `json:"WorkflowId"`
	Description               string             `json:"Description,omitempty"`
	Steps                     []workflowStepJSON `json:"Steps"`
	OnExceptionSteps          []workflowStepJSON `json:"OnExceptionSteps,omitempty"`
	StructuredLogDestinations []string           `json:"StructuredLogDestinations,omitempty"`
	Tags                      []tagJSON          `json:"Tags,omitempty"`
}

type describeWorkflowResponse struct {
	Workflow describedWorkflowJSON `json:"Workflow"`
}

func (h *Handler) describeWorkflow(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *workflowIDRequest) (any, error) {
		wf, err := h.transfer.DescribeWorkflow(ctx, req.WorkflowID)
		if err != nil {
			return nil, err
		}

		return describeWorkflowResponse{Workflow: describedWorkflowJSON{
			Arn:                       wf.Arn,
			WorkflowID:                wf.WorkflowID,
			Description:               wf.Description,
			Steps:                     stepsToWire(wf.Steps),
			OnExceptionSteps:          stepsToWire(wf.OnExceptionSteps),
			StructuredLogDestinations: wf.StructuredLogDestinations,
			Tags:                      mapToTags(wf.Tags),
		}}, nil
	})
}

func (h *Handler) deleteWorkflow(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *workflowIDRequest) (any, error) {
		if err := h.transfer.DeleteWorkflow(ctx, req.WorkflowID); err != nil {
			return nil, err
		}

		return struct{}{}, nil
	})
}

type listWorkflowsRequest struct {
	NextToken  string `json:"NextToken"`
	MaxResults int32  `json:"MaxResults"`
}

type listedWorkflowJSON struct {
	Arn         string `json:"Arn"`
	Description string `json:"Description,omitempty"`
	WorkflowID  string `json:"WorkflowId"`
}

type listWorkflowsResponse struct {
	Workflows []listedWorkflowJSON `json:"Workflows"`
	NextToken string               `json:"NextToken,omitempty"`
}

func (h *Handler) listWorkflows(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *listWorkflowsRequest) (any, error) {
		items, next, err := h.transfer.ListWorkflows(ctx,
			driver.Pagination{NextToken: req.NextToken, MaxResults: req.MaxResults})
		if err != nil {
			return nil, err
		}

		out := make([]listedWorkflowJSON, 0, len(items))
		for _, it := range items {
			out = append(out, listedWorkflowJSON{Arn: it.Arn, Description: it.Description, WorkflowID: it.WorkflowID})
		}

		return listWorkflowsResponse{Workflows: out, NextToken: next}, nil
	})
}
