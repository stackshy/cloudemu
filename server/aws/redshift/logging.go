package redshift

import (
	"context"
	"encoding/xml"
	"net/http"

	redshiftprovider "github.com/stackshy/cloudemu/v2/providers/aws/redshift"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
)

// loggingManager is the AWS-only audit logging surface.
type loggingManager interface {
	EnableLogging(ctx context.Context, id string, in *redshiftprovider.LoggingStatus) (*redshiftprovider.LoggingStatus, error)
	DisableLogging(ctx context.Context, id string) (*redshiftprovider.LoggingStatus, error)
	DescribeLoggingStatus(ctx context.Context, id string) (*redshiftprovider.LoggingStatus, error)
}

// loggingStatusXML is the LoggingStatus shape. The delivery times are left out:
// cloudemu writes no log files.
type loggingStatusXML struct {
	LoggingEnabled     bool           `xml:"LoggingEnabled"`
	BucketName         string         `xml:"BucketName,omitempty"`
	S3KeyPrefix        string         `xml:"S3KeyPrefix,omitempty"`
	LogDestinationType string         `xml:"LogDestinationType,omitempty"`
	LogExports         *logExportsXML `xml:"LogExports,omitempty"`
}

type logExportsXML struct {
	Member []string `xml:"member"`
}

type enableLoggingResponse struct {
	XMLName  xml.Name         `xml:"EnableLoggingResponse"`
	Xmlns    string           `xml:"xmlns,attr"`
	Result   loggingStatusXML `xml:"EnableLoggingResult"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

type disableLoggingResponse struct {
	XMLName  xml.Name         `xml:"DisableLoggingResponse"`
	Xmlns    string           `xml:"xmlns,attr"`
	Result   loggingStatusXML `xml:"DisableLoggingResult"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

type describeLoggingStatusResponse struct {
	XMLName  xml.Name         `xml:"DescribeLoggingStatusResponse"`
	Xmlns    string           `xml:"xmlns,attr"`
	Result   loggingStatusXML `xml:"DescribeLoggingStatusResult"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

func toLoggingStatusXML(s *redshiftprovider.LoggingStatus) loggingStatusXML {
	out := loggingStatusXML{
		LoggingEnabled:     s.Enabled,
		BucketName:         s.BucketName,
		S3KeyPrefix:        s.S3KeyPrefix,
		LogDestinationType: s.DestinationType,
	}

	if len(s.LogExports) > 0 {
		out.LogExports = &logExportsXML{Member: s.LogExports}
	}

	return out
}

func (h *Handler) enableLogging(w http.ResponseWriter, r *http.Request) {
	mgr, ok := h.db.(loggingManager)
	if !ok {
		writeUnsupported(w, r)
		return
	}

	status, err := mgr.EnableLogging(r.Context(), r.Form.Get("ClusterIdentifier"), &redshiftprovider.LoggingStatus{
		DestinationType: r.Form.Get("LogDestinationType"),
		BucketName:      r.Form.Get("BucketName"),
		S3KeyPrefix:     r.Form.Get("S3KeyPrefix"),
		LogExports:      awsquery.ListStrings(r.Form, "LogExports.member"),
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, enableLoggingResponse{
		Xmlns: Namespace, Result: toLoggingStatusXML(status), Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

func (h *Handler) disableLogging(w http.ResponseWriter, r *http.Request) {
	mgr, ok := h.db.(loggingManager)
	if !ok {
		writeUnsupported(w, r)
		return
	}

	status, err := mgr.DisableLogging(r.Context(), r.Form.Get("ClusterIdentifier"))
	if err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, disableLoggingResponse{
		Xmlns: Namespace, Result: toLoggingStatusXML(status), Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

// describeLoggingStatus reports a cluster's audit logging configuration.
// Terraform's aws_redshift_cluster read calls it for every cluster.
func (h *Handler) describeLoggingStatus(w http.ResponseWriter, r *http.Request) {
	mgr, ok := h.db.(loggingManager)
	if !ok {
		writeUnsupported(w, r)
		return
	}

	status, err := mgr.DescribeLoggingStatus(r.Context(), r.Form.Get("ClusterIdentifier"))
	if err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, describeLoggingStatusResponse{
		Xmlns: Namespace, Result: toLoggingStatusXML(status), Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}
