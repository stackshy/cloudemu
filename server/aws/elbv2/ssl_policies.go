package elbv2

import (
	"encoding/xml"
	"net/http"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

const (
	opDescribeSSLPolicies   = "DescribeSSLPolicies"
	opDescribeAccountLimits = "DescribeAccountLimits"
)

// maxLimitsPageSize is the largest PageSize DescribeSSLPolicies and
// DescribeAccountLimits accept.
const maxLimitsPageSize = 400

type sslCipherXML struct {
	Name     string `xml:"Name"`
	Priority int    `xml:"Priority"`
}

type sslPolicyXML struct {
	Name                      string        `xml:"Name"`
	SslProtocols              stringListXML `xml:"SslProtocols"`
	Ciphers                   cipherListXML `xml:"Ciphers"`
	SupportedLoadBalancerType stringListXML `xml:"SupportedLoadBalancerTypes"`
}

type cipherListXML struct {
	Member []sslCipherXML `xml:"member"`
}

type describeSSLPoliciesResponse struct {
	XMLName xml.Name `xml:"DescribeSSLPoliciesResponse"`
	Xmlns   string   `xml:"xmlns,attr"`
	Result  struct {
		SslPolicies struct {
			Member []sslPolicyXML `xml:"member"`
		} `xml:"SslPolicies"`
		NextMarker string `xml:"NextMarker,omitempty"`
	} `xml:"DescribeSSLPoliciesResult"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

type limitXML struct {
	Name string `xml:"Name"`
	Max  string `xml:"Max"`
}

type describeAccountLimitsResponse struct {
	XMLName xml.Name `xml:"DescribeAccountLimitsResponse"`
	Xmlns   string   `xml:"xmlns,attr"`
	Result  struct {
		Limits struct {
			Member []limitXML `xml:"member"`
		} `xml:"Limits"`
		NextMarker string `xml:"NextMarker,omitempty"`
	} `xml:"DescribeAccountLimitsResult"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

// pageSizeParam reads PageSize, which must be 1..maxLimitsPageSize when given.
func pageSizeParam(r *http.Request) (int, error) {
	pageSize := formInt(r.Form.Get("PageSize"))
	if r.Form.Get("PageSize") != "" && (pageSize < 1 || pageSize > maxLimitsPageSize) {
		return 0, cerrors.Newf(cerrors.InvalidArgument, "PageSize must be between 1 and %d", maxLimitsPageSize)
	}

	return pageSize, nil
}

func (h *Handler) describeSSLPolicies(w http.ResponseWriter, r *http.Request) {
	d, ok := h.lb.(lbdriver.SSLPolicyDescriber)
	if !ok {
		writeUnsupported(w, opDescribeSSLPolicies)
		return
	}

	pageSize, err := pageSizeParam(r)
	if err != nil {
		writeErr(w, err)
		return
	}

	var names []string

	for _, n := range awsquery.CollectIndices(r.Form, "Names.member") {
		names = append(names, r.Form.Get("Names.member."+strconv.Itoa(n)))
	}

	policies, err := d.DescribeSSLPolicies(r.Context(), names, r.Form.Get("LoadBalancerType"))
	if err != nil {
		writeErr(w, err)
		return
	}

	start, end, next, err := pageWindow(r.Form.Get("Marker"), pageSize, len(policies))
	if err != nil {
		writeErr(w, err)
		return
	}

	resp := describeSSLPoliciesResponse{Xmlns: Namespace, Metadata: responseMetadata{RequestID: awsquery.RequestID}}
	resp.Result.NextMarker = next

	for i := range policies[start:end] {
		p := &policies[start+i]
		x := sslPolicyXML{
			Name:                      p.Name,
			SslProtocols:              stringListXML{Member: p.Protocols},
			SupportedLoadBalancerType: stringListXML{Member: p.SupportedLoadBalancers},
		}

		for _, c := range p.Ciphers {
			x.Ciphers.Member = append(x.Ciphers.Member, sslCipherXML{Name: c.Name, Priority: c.Priority})
		}

		resp.Result.SslPolicies.Member = append(resp.Result.SslPolicies.Member, x)
	}

	awsquery.WriteXMLResponse(w, resp)
}

func (h *Handler) describeAccountLimits(w http.ResponseWriter, r *http.Request) {
	d, ok := h.lb.(lbdriver.AccountLimitsDescriber)
	if !ok {
		writeUnsupported(w, opDescribeAccountLimits)
		return
	}

	pageSize, err := pageSizeParam(r)
	if err != nil {
		writeErr(w, err)
		return
	}

	limits, err := d.DescribeAccountLimits(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}

	start, end, next, err := pageWindow(r.Form.Get("Marker"), pageSize, len(limits))
	if err != nil {
		writeErr(w, err)
		return
	}

	resp := describeAccountLimitsResponse{Xmlns: Namespace, Metadata: responseMetadata{RequestID: awsquery.RequestID}}
	resp.Result.NextMarker = next

	for _, l := range limits[start:end] {
		resp.Result.Limits.Member = append(resp.Result.Limits.Member, limitXML{Name: l.Name, Max: l.Max})
	}

	awsquery.WriteXMLResponse(w, resp)
}
