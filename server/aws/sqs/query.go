package sqs

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"

	sqsprov "github.com/stackshy/cloudemu/v2/providers/aws/sqs"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
)

// queryNamespace is the XML namespace of SQS query replies and errors.
const queryNamespace = "http://queue.amazonaws.com/doc/2012-11-05/"

// paramError is a query parameter whose value does not fit its member.
type paramError struct{ name, value string }

func (e *paramError) Error() string {
	return "Value " + e.value + " for parameter " + e.name + " is invalid. Reason: Must be an integer."
}

// serveQuery serves an SQS request in the query protocol, which SQS spoke
// before AwsJson1_0 and which older SDKs and hand-written clients still send:
// form parameters in, XML out. It turns the form into the JSON request of the
// same operation, serves that through the JSON dispatch and renders the JSON
// reply as XML, so both protocols run one implementation of each operation.
func (h *Handler) serveQuery(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeQueryError(w, http.StatusBadRequest, awsquery.FaultSender, "MalformedQueryString", err.Error())
		return
	}

	action := r.Form.Get("Action")

	ref, ok := queueOps[action]
	if !ok {
		writeQueryError(w, http.StatusBadRequest, awsquery.FaultSender, "InvalidAction",
			"The action "+action+" is not valid for this web service.")

		return
	}

	body, err := jsonRequest(r, action, ref)
	if err != nil {
		writeQueryError(w, http.StatusBadRequest, awsquery.FaultSender, "InvalidParameterValue", err.Error())
		return
	}

	jr := r.Clone(r.Context())
	jr.Body = io.NopCloser(bytes.NewReader(body))
	jr.ContentLength = int64(len(body))
	jr.Header.Set("X-Amz-Target", targetPrefix+action)
	jr.Header.Set("Content-Type", "application/x-amz-json-1.0")

	rec := httptest.NewRecorder()
	h.serveJSON(rec, jr)

	if rec.Code >= http.StatusBadRequest {
		writeQueryErrorFromJSON(w, rec)
		return
	}

	writeQueryReply(w, action, rec.Body.Bytes())
}

// jsonRequest is the JSON request body of the operation a query request names.
//
//nolint:goconst // SQS wire member names
func jsonRequest(r *http.Request, action string, ref queueRef) ([]byte, error) {
	in, err := queryRequest(r.Form)
	if err != nil {
		return nil, err
	}

	// CreateQueue names its tags member "tags" in JSON.
	if tags, ok := in["Tags"]; ok && action == "CreateQueue" {
		in["tags"] = tags
		delete(in, "Tags")
	}

	if _, ok := in["QueueUrl"]; !ok && ref == refQueueURL {
		if u := pathQueueURL(r); u != "" {
			in["QueueUrl"] = u
		}
	}

	return json.Marshal(in)
}

// pathQueueURL is the queue URL a query request was sent to, when its path is
// a queue's, or "". Older SQS clients send queue operations to the queue URL
// and leave out the QueueUrl parameter.
func pathQueueURL(r *http.Request) string {
	u := wire.RequestScheme(r) + "://" + r.Host + strings.TrimSuffix(r.URL.Path, "/")
	if _, _, _, ok := sqsprov.SplitQueueURL(u); !ok {
		return ""
	}

	return u
}

// memberKind is how a query parameter carries a JSON request member.
type memberKind int

const (
	kindString    memberKind = iota // Name=value
	kindInt                         // Name=123
	kindList                        // Name.N=value
	kindNameValue                   // Name.N.Name, Name.N.Value
	kindKeyValue                    // Name.N.Key, Name.N.Value
	kindAttrValue                   // Name.N.Name, Name.N.Value.DataType|StringValue|BinaryValue
	kindEntries                     // Name.N.<member>
)

// queryMember is the JSON member a query parameter carries, and how.
type queryMember struct {
	member string
	kind   memberKind
}

// queryMemberOf maps the first segment of a query parameter to its JSON
// request member, from the SQS service model: a member's query name is its
// locationName, and its lists and maps are flattened. Action, Version and the
// signature parameters have no member.
//
//nolint:goconst // SQS wire member names, one case each
func queryMemberOf(name string) (queryMember, bool) {
	switch name {
	case "QueueName", "QueueUrl", "QueueNamePrefix", "NextToken", "QueueOwnerAWSAccountId", "MessageBody",
		"MessageGroupId", "MessageDeduplicationId", "ReceiveRequestAttemptId", "ReceiptHandle", "Label",
		"SourceArn", "DestinationArn", "TaskHandle", "Id":
		return queryMember{name, kindString}, true
	case "DelaySeconds", "MaxNumberOfMessages", "WaitTimeSeconds", "VisibilityTimeout", "MaxResults",
		"MaxNumberOfMessagesPerSecond":
		return queryMember{name, kindInt}, true
	case "AttributeName", "MessageAttributeName", "MessageSystemAttributeName", "TagKey", "AWSAccountId":
		return queryMember{name + "s", kindList}, true
	case "ActionName":
		return queryMember{"Actions", kindList}, true
	case "Attribute":
		return queryMember{"Attributes", kindNameValue}, true
	case "Tag":
		return queryMember{"Tags", kindKeyValue}, true
	case "MessageAttribute", "MessageSystemAttribute":
		return queryMember{name + "s", kindAttrValue}, true
	case "SendMessageBatchRequestEntry", "DeleteMessageBatchRequestEntry", "ChangeMessageVisibilityBatchRequestEntry":
		return queryMember{"Entries", kindEntries}, true
	}

	return queryMember{}, false
}

// queryRequest turns the parameters of a query request into the members of
// the JSON request of the same operation.
func queryRequest(form url.Values) (map[string]any, error) {
	names := map[string]bool{}

	for k := range form {
		name, _, _ := strings.Cut(k, ".")
		names[name] = true
	}

	out := map[string]any{}

	for name := range names {
		m, ok := queryMemberOf(name)
		if !ok {
			continue
		}

		v, err := m.decode(form, name)
		if err != nil {
			return nil, err
		}

		out[m.member] = v
	}

	return out, nil
}

// decode reads the member from the parameters named name.
func (m queryMember) decode(form url.Values, name string) (any, error) {
	switch m.kind {
	case kindInt:
		n, err := strconv.Atoi(form.Get(name))
		if err != nil {
			return nil, &paramError{name: name, value: form.Get(name)}
		}

		return n, nil
	case kindList:
		var out []string
		for _, i := range awsquery.CollectIndices(form, name) {
			out = append(out, form.Get(indexed(name, i)))
		}

		return out, nil
	case kindNameValue:
		return pairs(form, name, "Name"), nil
	case kindKeyValue:
		return pairs(form, name, "Key"), nil
	case kindAttrValue:
		return attrValues(form, name), nil
	case kindEntries:
		return entries(form, name)
	case kindString:
	}

	return form.Get(name), nil
}

// pairs reads a flattened map whose entries hold key and Value.
func pairs(form url.Values, name, key string) map[string]string {
	out := map[string]string{}

	for _, i := range awsquery.CollectIndices(form, name) {
		out[form.Get(indexed(name, i)+"."+key)] = form.Get(indexed(name, i) + ".Value")
	}

	return out
}

// indexed is the name of entry i of a flattened list or map.
func indexed(name string, i int) string { return name + "." + strconv.Itoa(i) }

// attrValues reads flattened message attributes into the JSON map of
// MessageAttributeValue.
func attrValues(form url.Values, name string) map[string]map[string]string {
	out := map[string]map[string]string{}

	for _, i := range awsquery.CollectIndices(form, name) {
		p := indexed(name, i)
		v := map[string]string{}

		for _, f := range []string{"DataType", "StringValue", "BinaryValue"} {
			if s := form.Get(p + ".Value." + f); s != "" {
				v[f] = s
			}
		}

		out[form.Get(p+".Name")] = v
	}

	return out
}

// entries reads the entries of a batch request, each as its own request.
func entries(form url.Values, name string) ([]map[string]any, error) {
	var out []map[string]any

	for _, i := range awsquery.CollectIndices(form, name) {
		prefix := indexed(name, i) + "."
		sub := url.Values{}

		for k, v := range form {
			if rest, ok := strings.CutPrefix(k, prefix); ok {
				sub[rest] = v
			}
		}

		entry, err := queryRequest(sub)
		if err != nil {
			return nil, err
		}

		out = append(out, entry)
	}

	return out, nil
}

// queryHasNoResult reports whether the query reply of action has no
// <action>Result element: the operations with no output.
//
//nolint:goconst // SQS operation names, one case each
func queryHasNoResult(action string) bool {
	switch action {
	case "DeleteQueue", "DeleteMessage", "ChangeMessageVisibility", "SetQueueAttributes", "PurgeQueue",
		"TagQueue", "UntagQueue", "AddPermission", "RemovePermission":
		return true
	}

	return false
}

// writeQueryReply renders the JSON reply of action as its query XML.
func writeQueryReply(w http.ResponseWriter, action string, body []byte) {
	var out map[string]any

	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	_ = dec.Decode(&out)

	var b strings.Builder

	b.WriteString(xml.Header)
	b.WriteString("<" + action + `Response xmlns="` + queryNamespace + `">`)

	if !queryHasNoResult(action) {
		b.WriteString("<" + action + "Result>")
		writeQueryMembers(&b, action, out)
		b.WriteString("</" + action + "Result>")
	}

	b.WriteString("<ResponseMetadata><RequestId>" + awsquery.RequestID + "</RequestId></ResponseMetadata>")
	b.WriteString("</" + action + "Response>")

	w.Header().Set("Content-Type", "text/xml")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, b.String())
}

// writeQueryMembers writes the members of a JSON structure in name order.
func writeQueryMembers(b *strings.Builder, action string, m map[string]any) {
	names := make([]string, 0, len(m))
	for k := range m {
		names = append(names, k)
	}

	sort.Strings(names)

	for _, name := range names {
		writeQueryMember(b, action, name, m[name])
	}
}

// writeQueryMember writes one JSON member: a list or a map flattened under
// its query name, anything else as one element.
func writeQueryMember(b *strings.Builder, action, name string, v any) {
	switch v := v.(type) {
	case []any:
		item := queryListItem(action, name)
		for _, e := range v {
			writeQueryValue(b, action, item, e)
		}
	case map[string]any:
		entry, key, ok := queryMapEntry(name)
		if !ok {
			writeQueryValue(b, action, name, v)
			return
		}

		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}

		sort.Strings(keys)

		for _, k := range keys {
			b.WriteString("<" + entry + "><" + key + ">" + escapeXML(k) + "</" + key + ">")
			writeQueryValue(b, action, "Value", v[k])
			b.WriteString("</" + entry + ">")
		}
	default:
		writeQueryValue(b, action, name, v)
	}
}

// writeQueryValue writes v as the element name.
func writeQueryValue(b *strings.Builder, action, name string, v any) {
	var text string

	switch v := v.(type) {
	case map[string]any:
		b.WriteString("<" + name + ">")
		writeQueryMembers(b, action, v)
		b.WriteString("</" + name + ">")

		return
	case string:
		text = escapeXML(v)
	case json.Number:
		text = v.String()
	case bool:
		text = strconv.FormatBool(v)
	default:
		return
	}

	b.WriteString("<" + name + ">" + text + "</" + name + ">")
}

// queryListItem is the element name of each item of a flattened list member.
//
//nolint:goconst // SQS wire member names, one case each
func queryListItem(action, member string) string {
	switch member {
	case "QueueUrls", "queueUrls":
		return "QueueUrl"
	case "Messages":
		return "Message"
	case "Successful":
		return action + "ResultEntry"
	case "Failed":
		return "BatchResultErrorEntry"
	case "Results":
		return "ListMessageMoveTasksResultEntry"
	case "StringListValues":
		return "StringListValue"
	case "BinaryListValues":
		return "BinaryListValue"
	}

	return member
}

// queryMapEntry is the entry and key element names of a flattened map
// member; ok is false for a member that is a structure.
//
//nolint:goconst // SQS wire member names, one case each
func queryMapEntry(member string) (entry, key string, ok bool) {
	switch member {
	case "Attributes":
		return "Attribute", "Name", true
	case "MessageAttributes":
		return "MessageAttribute", "Name", true
	case "Tags":
		return "Tag", "Key", true
	}

	return "", "", false
}

func escapeXML(s string) string {
	var b strings.Builder

	_ = xml.EscapeText(&b, []byte(s))

	return b.String()
}

// writeQueryError writes an SQS query error.
func writeQueryError(w http.ResponseWriter, status int, fault, code, msg string) {
	awsquery.WriteErrorResponse(w, status, queryNamespace, fault, code, msg)
}

// writeQueryErrorFromJSON renders a JSON error reply as the query error: the
// legacy query code from X-Amzn-Query-Error when the JSON error carries one,
// else its __type.
func writeQueryErrorFromJSON(w http.ResponseWriter, rec *httptest.ResponseRecorder) {
	var body struct {
		Type    string `json:"__type"`
		Message string `json:"Message"`
	}

	_ = json.Unmarshal(rec.Body.Bytes(), &body)

	code, fault := body.Type, awsquery.FaultSender
	if rec.Code >= http.StatusInternalServerError {
		fault = awsquery.FaultReceiver
	}

	if legacy := rec.Header().Get("X-Amzn-Query-Error"); legacy != "" {
		c, f, _ := strings.Cut(legacy, ";")
		code = c

		if f != "" {
			fault = f
		}
	}

	writeQueryError(w, rec.Code, fault, code, body.Message)
}
