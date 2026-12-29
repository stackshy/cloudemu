package redshift

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func (h *Handler) getClusterCredentials(w http.ResponseWriter, r *http.Request) {
	issuer, ok := h.db.(rdbdriver.RedshiftCredentials)
	if !ok {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "GetClusterCredentials is not supported"))
		return
	}

	form := r.Form

	creds, err := issuer.GetClusterCredentials(r.Context(), rdbdriver.ClusterCredentialsInput{
		ClusterID:       form.Get("ClusterIdentifier"),
		DBUser:          form.Get("DbUser"),
		DurationSeconds: formInt(form.Get("DurationSeconds")),
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, getClusterCredentialsResponse{
		Xmlns: Namespace,
		Result: clusterCredentialsResult{
			DBUser:     creds.DBUser,
			DBPassword: creds.DBPassword,
			Expiration: creds.Expiration.Format("2006-01-02T15:04:05.000Z"),
		},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}
