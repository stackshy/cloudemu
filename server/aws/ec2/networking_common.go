package ec2

import (
	"encoding/xml"
	"net/http"
	"sort"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
)

const filterState = "state"

// pageNetworkingXML stable-sorts the already-filtered items by their id, then
// applies the request's MaxResults/NextToken paging, returning the page and the
// NextToken to echo (empty on the last page). The VPC-family Describe handlers
// share it so every resource paginates identically. The driver/memstore iterate
// in map order, so sorting first is what makes the base64 cursor stable across
// calls (matching how groupReservations sorts before paging DescribeInstances).
func pageNetworkingXML[X any](items []X, r *http.Request, idOf func(X) string) (page []X, next string) {
	sort.Slice(items, func(i, j int) bool { return idOf(items[i]) < idOf(items[j]) })

	return paginateXML(items, r.Form.Get("MaxResults"), r.Form.Get("NextToken"), idOf)
}

// stripCodePrefix removes the internal "<Code>: " routing marker some driver
// messages carry (used by the wire layer to pick the right EC2 error code) so it
// never leaks into the user-facing <Message>. Real EC2 messages carry no such
// prefix. The prefix is only trimmed when present, leaving other messages as-is.
func stripCodePrefix(msg, prefix string) string {
	return strings.TrimPrefix(msg, prefix)
}

// writeInvalidVPCIfMissing reports whether err is the driver's "referenced VPC
// does not exist" NotFound and, if so, answers InvalidVpcID.NotFound. The
// Create{Subnet,SecurityGroup,RouteTable} actions all take a VpcId; when that
// VPC is absent real EC2 reports InvalidVpcID.NotFound (the VPC is the missing
// resource) rather than the created resource's own NotFound code, which would
// wrongly tell the caller the not-yet-created subnet/group/table is missing.
func writeInvalidVPCIfMissing(w http.ResponseWriter, err error) bool {
	if cerrors.IsNotFound(err) && strings.Contains(strings.ToLower(cerrors.Message(err)), "vpc ") {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, codeVpcNotFound, cerrors.Message(err)))
		return true
	}

	return false
}

// writeReturnTrue writes the common EC2 "<return>true</return>" acknowledgement
// with a caller-supplied response root element (set at runtime via xml.Name).
// SDK output shapes ignore unknown fields, so a return element is harmless even
// for actions whose real response carries only a requestId.
func writeReturnTrue(w http.ResponseWriter, rootElement string) {
	awsquery.WriteXMLResponse(w, struct {
		XMLName   xml.Name
		Xmlns     string `xml:"xmlns,attr"`
		RequestID string `xml:"requestId"`
		Return    bool   `xml:"return"`
	}{
		XMLName:   xml.Name{Local: rootElement},
		Xmlns:     awsquery.Namespace,
		RequestID: awsquery.RequestID,
		Return:    true,
	})
}
