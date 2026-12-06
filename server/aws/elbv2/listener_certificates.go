package elbv2

import (
	"encoding/xml"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

const (
	actionAddListenerCertificates      = "AddListenerCertificates"
	actionRemoveListenerCertificates   = "RemoveListenerCertificates"
	actionDescribeListenerCertificates = "DescribeListenerCertificates"
)

// maxCertificatePageSize is the largest PageSize DescribeListenerCertificates
// accepts.
const maxCertificatePageSize = 400

type listenerCertificatesResult struct {
	Certificates certificatesXML `xml:"Certificates"`
	NextMarker   string          `xml:"NextMarker,omitempty"`
}

type addListenerCertificatesResponse struct {
	XMLName  xml.Name                   `xml:"AddListenerCertificatesResponse"`
	Xmlns    string                     `xml:"xmlns,attr"`
	Result   listenerCertificatesResult `xml:"AddListenerCertificatesResult"`
	Metadata responseMetadata           `xml:"ResponseMetadata"`
}

type removeListenerCertificatesResponse struct {
	XMLName  xml.Name         `xml:"RemoveListenerCertificatesResponse"`
	Result   emptyResult      `xml:"RemoveListenerCertificatesResult"`
	Xmlns    string           `xml:"xmlns,attr"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

type describeListenerCertificatesResponse struct {
	XMLName  xml.Name                   `xml:"DescribeListenerCertificatesResponse"`
	Xmlns    string                     `xml:"xmlns,attr"`
	Result   listenerCertificatesResult `xml:"DescribeListenerCertificatesResult"`
	Metadata responseMetadata           `xml:"ResponseMetadata"`
}

// certificateArns returns the CertificateArn of each Certificates.member entry.
func certificateArns(r *http.Request) []string {
	certs := parseCertificates(r.Form, "Certificates.member")
	arns := make([]string, 0, len(certs))

	for _, c := range certs {
		arns = append(arns, c.CertificateArn)
	}

	return arns
}

// certificateMembers renders certificates as ELBv2 Certificates members.
func certificateMembers(certs []lbdriver.Certificate) certificatesXML {
	out := certificatesXML{Member: make([]certificateXML, 0, len(certs))}
	for _, c := range certs {
		out.Member = append(out.Member, certificateXML{CertificateArn: c.CertificateArn, IsDefault: c.IsDefault})
	}

	return out
}

// addListenerCertificates adds certificates to a listener's additional list.
func (h *Handler) addListenerCertificates(w http.ResponseWriter, r *http.Request) {
	store, ok := h.lb.(lbdriver.ListenerCertificateStore)
	if !ok {
		writeUnsupported(w, actionAddListenerCertificates)
		return
	}

	added, err := store.AddListenerCertificates(r.Context(), r.Form.Get("ListenerArn"), certificateArns(r))
	if err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, addListenerCertificatesResponse{
		Xmlns:    Namespace,
		Result:   listenerCertificatesResult{Certificates: certificateMembers(added)},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

// removeListenerCertificates removes certificates from a listener's additional
// list.
func (h *Handler) removeListenerCertificates(w http.ResponseWriter, r *http.Request) {
	store, ok := h.lb.(lbdriver.ListenerCertificateStore)
	if !ok {
		writeUnsupported(w, actionRemoveListenerCertificates)
		return
	}

	if err := store.RemoveListenerCertificates(r.Context(), r.Form.Get("ListenerArn"), certificateArns(r)); err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, removeListenerCertificatesResponse{
		Xmlns:    Namespace,
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

// describeListenerCertificates lists a listener's default certificate and its
// additional certificates, paged by Marker/PageSize.
func (h *Handler) describeListenerCertificates(w http.ResponseWriter, r *http.Request) {
	store, ok := h.lb.(lbdriver.ListenerCertificateStore)
	if !ok {
		writeUnsupported(w, actionDescribeListenerCertificates)
		return
	}

	pageSize := formInt(r.Form.Get("PageSize"))
	if r.Form.Get("PageSize") != "" && (pageSize < 1 || pageSize > maxCertificatePageSize) {
		writeErr(w, cerrors.Newf(cerrors.InvalidArgument,
			"PageSize must be between 1 and %d", maxCertificatePageSize))

		return
	}

	certs, err := store.ListListenerCertificates(r.Context(), r.Form.Get("ListenerArn"))
	if err != nil {
		writeErr(w, err)
		return
	}

	start, end, next, err := pageWindow(r.Form.Get("Marker"), pageSize, len(certs))
	if err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, describeListenerCertificatesResponse{
		Xmlns:    Namespace,
		Result:   listenerCertificatesResult{Certificates: certificateMembers(certs[start:end]), NextMarker: next},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}
