package sagemaker

import "github.com/stackshy/cloudemu/v2/services/sagemaker/driver"

// wireDataCapture is the JSON shape of an endpoint config's DataCaptureConfig.
type wireDataCapture struct {
	EnableCapture             bool                `json:"EnableCapture"`
	InitialSamplingPercentage int                 `json:"InitialSamplingPercentage"`
	DestinationS3Uri          string              `json:"DestinationS3Uri"`
	KmsKeyID                  string              `json:"KmsKeyId,omitempty"`
	CaptureOptions            []wireCaptureOption `json:"CaptureOptions"`
	CaptureContentTypeHeader  *wireCaptureHeader  `json:"CaptureContentTypeHeader,omitempty"`
}

type wireCaptureOption struct {
	CaptureMode string `json:"CaptureMode"`
}

type wireCaptureHeader struct {
	CsvContentTypes  []string `json:"CsvContentTypes,omitempty"`
	JSONContentTypes []string `json:"JsonContentTypes,omitempty"`
}

func toDataCapture(in *wireDataCapture) *driver.DataCaptureConfig {
	if in == nil {
		return nil
	}

	out := &driver.DataCaptureConfig{
		EnableCapture: in.EnableCapture, InitialSamplingPercentage: in.InitialSamplingPercentage,
		DestinationS3URI: in.DestinationS3Uri, KMSKeyID: in.KmsKeyID,
	}

	for _, o := range in.CaptureOptions {
		out.CaptureModes = append(out.CaptureModes, o.CaptureMode)
	}

	if h := in.CaptureContentTypeHeader; h != nil {
		out.CSVContentTypes, out.JSONContentTypes = h.CsvContentTypes, h.JSONContentTypes
	}

	return out
}

func fromDataCapture(in *driver.DataCaptureConfig) wireDataCapture {
	out := wireDataCapture{
		EnableCapture: in.EnableCapture, InitialSamplingPercentage: in.InitialSamplingPercentage,
		DestinationS3Uri: in.DestinationS3URI, KmsKeyID: in.KMSKeyID,
		CaptureOptions: make([]wireCaptureOption, 0, len(in.CaptureModes)),
	}

	for _, mode := range in.CaptureModes {
		out.CaptureOptions = append(out.CaptureOptions, wireCaptureOption{CaptureMode: mode})
	}

	if len(in.CSVContentTypes)+len(in.JSONContentTypes) > 0 {
		out.CaptureContentTypeHeader = &wireCaptureHeader{CsvContentTypes: in.CSVContentTypes, JSONContentTypes: in.JSONContentTypes}
	}

	return out
}
