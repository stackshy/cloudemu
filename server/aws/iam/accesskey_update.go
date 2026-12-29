package iam

import (
	"encoding/xml"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
)

type updateAccessKeyResponse struct {
	XMLName  xml.Name         `xml:"UpdateAccessKeyResponse"`
	Xmlns    string           `xml:"xmlns,attr"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

func (h *Handler) updateAccessKey(w http.ResponseWriter, r *http.Request) {
	upd, ok := h.iam.(iamdriver.AccessKeyUpdater)
	if !ok {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "access key updates not supported"))
		return
	}

	if err := upd.UpdateAccessKey(r.Context(),
		r.Form.Get("UserName"), r.Form.Get("AccessKeyId"), r.Form.Get("Status")); err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, updateAccessKeyResponse{
		Xmlns: Namespace, Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}
