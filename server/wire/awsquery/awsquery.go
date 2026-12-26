// Package awsquery provides parsers and encoders for the AWS query-protocol
// wire format used by EC2, Auto-Scaling, STS, and several other services.
//
// The query protocol is a POST (or GET) with form-encoded parameters where
// lists are flattened with dotted indices:
//
//	Action=RunInstances&ImageId=ami-123&InstanceType=t2.micro
//	  &SecurityGroupId.1=sg-a&SecurityGroupId.2=sg-b
//	  &TagSpecification.1.ResourceType=instance
//	  &TagSpecification.1.Tag.1.Key=Name
//	  &TagSpecification.1.Tag.1.Value=my-box
//	  &Filter.1.Name=instance-state-name&Filter.1.Value.1=running
//
// Responses are XML envelopes carrying a RequestId and a service-specific
// payload under a top-level <ActionResponse> element.
package awsquery

import (
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire"
)

// Namespace is the XML namespace for AWS EC2 responses.
const Namespace = "http://ec2.amazonaws.com/doc/2016-11-15/"

// RequestID is the stub request id embedded in every response. Real AWS uses
// UUIDs; any well-formed value satisfies SDK clients.
const RequestID = "00000000-0000-0000-0000-000000000000"

// Filter is one entry parsed from a Filter.N parameter group.
type Filter struct {
	Name   string
	Values []string
}

// TagSpec is one entry parsed from a TagSpecification.N parameter group.
type TagSpec struct {
	ResourceType string
	Tags         map[string]string
}

// ListStrings collects values of a flattened string list from form parameters.
// For prefix "SecurityGroupId" it returns values for keys
// "SecurityGroupId.1", "SecurityGroupId.2", ... in index order.
func ListStrings(form url.Values, prefix string) []string {
	indexed := collectIndices(form, prefix)
	if len(indexed) == 0 {
		return nil
	}

	out := make([]string, 0, len(indexed))

	for _, idx := range indexed {
		key := prefix + "." + strconv.Itoa(idx)
		if v := form.Get(key); v != "" {
			out = append(out, v)
		}
	}

	return out
}

// Filters parses Filter.N.Name / Filter.N.Value.M groups into []Filter.
func Filters(form url.Values) []Filter {
	indexed := collectIndices(form, "Filter")
	if len(indexed) == 0 {
		return nil
	}

	out := make([]Filter, 0, len(indexed))

	for _, idx := range indexed {
		base := "Filter." + strconv.Itoa(idx)

		name := form.Get(base + ".Name")
		if name == "" {
			continue
		}

		values := ListStrings(form, base+".Value")
		out = append(out, Filter{Name: name, Values: values})
	}

	return out
}

// TagSpecs parses TagSpecification.N.ResourceType plus
// TagSpecification.N.Tag.M.Key / TagSpecification.N.Tag.M.Value groups.
func TagSpecs(form url.Values) []TagSpec {
	indexed := collectIndices(form, "TagSpecification")
	if len(indexed) == 0 {
		return nil
	}

	out := make([]TagSpec, 0, len(indexed))

	for _, idx := range indexed {
		base := "TagSpecification." + strconv.Itoa(idx)
		spec := TagSpec{
			ResourceType: form.Get(base + ".ResourceType"),
			Tags:         parseTagMap(form, base+".Tag"),
		}
		out = append(out, spec)
	}

	return out
}

// FlatTags parses the simpler Tag.N.Key / Tag.N.Value form used by APIs such
// as CreateTags on an existing resource. The prefix is typically "Tag".
func FlatTags(form url.Values, prefix string) map[string]string {
	return parseTagMap(form, prefix)
}

func parseTagMap(form url.Values, prefix string) map[string]string {
	indexed := collectIndices(form, prefix)
	if len(indexed) == 0 {
		return nil
	}

	out := make(map[string]string, len(indexed))

	for _, idx := range indexed {
		base := prefix + "." + strconv.Itoa(idx)

		k := form.Get(base + ".Key")
		if k == "" {
			continue
		}

		out[k] = form.Get(base + ".Value")
	}

	return out
}

// CollectIndices returns the unique ascending N values for which any form key
// starts with "<prefix>.N" or "<prefix>.N.*". Exposed so sibling packages
// parsing deeply-nested AWS wire structures can reuse the same logic.
func CollectIndices(form url.Values, prefix string) []int {
	return collectIndices(form, prefix)
}

func collectIndices(form url.Values, prefix string) []int {
	seen := make(map[int]struct{})
	dot := prefix + "."

	for key := range form {
		if !strings.HasPrefix(key, dot) {
			continue
		}

		rest := key[len(dot):]

		end := strings.Index(rest, ".")
		if end < 0 {
			end = len(rest)
		}

		n, err := strconv.Atoi(rest[:end])
		if err != nil {
			continue
		}

		seen[n] = struct{}{}
	}

	if len(seen) == 0 {
		return nil
	}

	out := make([]int, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}

	sort.Ints(out)

	return out
}

// WriteXMLResponse marshals a pre-built response envelope to the client. The
// caller's struct is expected to carry an XMLName of "<Action>Response" and
// an xmlns attr (see examples in server/aws/ec2). This function only handles
// the HTTP preamble so every op has a uniform response path.
func WriteXMLResponse(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "text/xml")
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, xml.Header)

	_ = xml.NewEncoder(w).Encode(v)
}

// ec2ErrorResponse is the error body of the ec2Query protocol, which only EC2
// speaks. Every other query service answers queryErrorResponse.
type ec2ErrorResponse struct {
	XMLName   xml.Name        `xml:"Response"`
	Errors    []ec2ErrorEntry `xml:"Errors>Error"`
	RequestID string          `xml:"RequestID"`
}

type ec2ErrorEntry struct {
	Code    string `xml:"Code"`
	Message string `xml:"Message"`
}

// WriteEC2Error writes an EC2 error response.
func WriteEC2Error(w http.ResponseWriter, status int, code, message string) {
	writeError(w, status, code, message, ec2ErrorResponse{
		Errors:    []ec2ErrorEntry{{Code: code, Message: message}},
		RequestID: RequestID,
	})
}

func writeError(w http.ResponseWriter, status int, code, message string, body any) {
	wire.NoteError(w, code, message)
	w.Header().Set("Content-Type", "text/xml")
	w.WriteHeader(status)
	fmt.Fprint(w, xml.Header)

	_ = xml.NewEncoder(w).Encode(body)
}

// queryErrorResponse is the error body of the awsQuery protocol (SQS, SNS,
// IAM, STS and the other services that speak it): ErrorResponse at the root,
// one Error with its fault type, and the RequestId.
type queryErrorResponse struct {
	XMLName   xml.Name        `xml:"ErrorResponse"`
	Namespace string          `xml:"xmlns,attr,omitempty"`
	Error     queryErrorEntry `xml:"Error"`
	RequestID string          `xml:"RequestId"`
}

type queryErrorEntry struct {
	Type    string `xml:"Type"`
	Code    string `xml:"Code"`
	Message string `xml:"Message"`
}

// Fault types of an awsQuery error.
const (
	FaultSender   = "Sender"
	FaultReceiver = "Receiver"
)

// WriteErrorResponse writes an awsQuery error in the service's XML namespace,
// with fault FaultSender for an error of the caller or FaultReceiver for one of
// the service.
func WriteErrorResponse(w http.ResponseWriter, status int, namespace, fault, code, message string) {
	writeError(w, status, code, message, queryErrorResponse{
		Namespace: namespace,
		Error:     queryErrorEntry{Type: fault, Code: code, Message: message},
		RequestID: RequestID,
	})
}

// WriteQueryError writes an awsQuery error in the service's XML namespace. A
// 5xx is the service's fault, everything else the caller's.
func WriteQueryError(w http.ResponseWriter, namespace string, status int, code, message string) {
	fault := FaultSender
	if status >= http.StatusInternalServerError {
		fault = FaultReceiver
	}

	WriteErrorResponse(w, status, namespace, fault, code, message)
}

// WriteRequestError writes an error of a request that no handler answers: the
// EC2 envelope when the request is signed for EC2, else the awsQuery one.
func WriteRequestError(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	if CredentialScopeService(r.Header.Get("Authorization")) == "ec2" {
		WriteEC2Error(w, status, code, message)
		return
	}

	WriteQueryError(w, "", status, code, message)
}

// CredentialScopeService extracts the service name from a SigV4 Authorization
// header's credential scope: "Credential=AKID/20260101/us-east-1/<service>/aws4_request".
// It returns "" when the header is absent or malformed. Handlers use it to
// disambiguate generic action names (e.g. ListTagsForResource) that several
// query-protocol services share on the same wire.
func CredentialScopeService(auth string) string {
	i := strings.Index(auth, "Credential=")
	if i < 0 {
		return ""
	}

	parts := strings.Split(auth[i+len("Credential="):], "/")

	// A well-formed credential scope is AKID/DATE/REGION/SERVICE/aws4_request:
	// require all five so a truncated scope yields "" rather than a stray field.
	const serviceField, scopeFields = 3, 5
	if len(parts) < scopeFields {
		return ""
	}

	return parts[serviceField]
}

// CredentialScopeRegion extracts the region from a SigV4 Authorization header's
// credential scope: "Credential=AKID/20260101/<region>/service/aws4_request".
// It returns "" when the header is absent or malformed, so callers fall back to
// their configured default region rather than a stray field. The wire protocols
// carry no region parameter, so the signature scope is the only statement of
// which region the caller addressed.
func CredentialScopeRegion(auth string) string {
	i := strings.Index(auth, "Credential=")
	if i < 0 {
		return ""
	}

	parts := strings.Split(auth[i+len("Credential="):], "/")

	// A well-formed credential scope is AKID/DATE/REGION/SERVICE/aws4_request:
	// require all five so a truncated scope yields "" rather than a stray field.
	const regionField, scopeFields = 2, 5
	if len(parts) < scopeFields || parts[regionField] == "" {
		return ""
	}

	return parts[regionField]
}

// formContentType is the content type of a query-protocol request body.
const formContentType = "application/x-www-form-urlencoded"

// IsFormPost reports whether r is a query-protocol call carried in a form
// body: a POST with a form content type and no X-Amz-Target, which names a
// JSON-protocol call instead.
func IsFormPost(r *http.Request) bool {
	return r.Method == http.MethodPost && r.Header.Get("X-Amz-Target") == "" &&
		strings.HasPrefix(r.Header.Get("Content-Type"), formContentType)
}
