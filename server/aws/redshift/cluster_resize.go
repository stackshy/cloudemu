package redshift

import (
	"context"
	"encoding/xml"
	"net/http"
	"net/url"

	redshiftprovider "github.com/stackshy/cloudemu/v2/providers/aws/redshift"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// clusterResizer is the AWS-only ResizeCluster surface.
type clusterResizer interface {
	ResizeCluster(ctx context.Context, in redshiftprovider.ResizeClusterInput) (*rdbdriver.Cluster, error)
}

type resizeClusterResponse struct {
	XMLName  xml.Name         `xml:"ResizeClusterResponse"`
	Xmlns    string           `xml:"xmlns,attr"`
	Result   clusterResult    `xml:"ResizeClusterResult"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

// resizeInput reads the ResizeCluster parameters. prefix is empty for the
// operation itself and names the nested message for a scheduled action.
func resizeInput(form url.Values, prefix string) redshiftprovider.ResizeClusterInput {
	return redshiftprovider.ResizeClusterInput{
		ClusterID:     form.Get(prefix + "ClusterIdentifier"),
		ClusterType:   form.Get(prefix + "ClusterType"),
		NodeType:      form.Get(prefix + "NodeType"),
		NumberOfNodes: formInt(form.Get(prefix + "NumberOfNodes")),
		Classic:       optionalFormBool(form, prefix+"Classic"),
	}
}

func (h *Handler) resizeCluster(w http.ResponseWriter, r *http.Request) {
	resizer, ok := h.db.(clusterResizer)
	if !ok {
		writeUnsupported(w, r)
		return
	}

	cluster, err := resizer.ResizeCluster(r.Context(), resizeInput(r.Form, ""))
	if err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, resizeClusterResponse{
		Xmlns:    Namespace,
		Result:   clusterResult{Cluster: toClusterXML(cluster)},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}
