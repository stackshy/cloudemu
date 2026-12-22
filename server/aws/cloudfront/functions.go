package cloudfront

import (
	"encoding/base64"
	"encoding/xml"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire"
	cfdriver "github.com/stackshy/cloudemu/v2/services/cloudfront/driver"
)

// functionPrefix roots the CloudFront Functions REST URLs.
const functionPrefix = apiPrefix + "/function"

// arnFunctionPrefix is the resource part of a function ARN.
const arnFunctionPrefix = "function/"

// Function sub-resource path segments.
const (
	describeSeg = "describe"
	publishSeg  = "publish"
	testSeg     = "test"
)

// The CloudFront Functions operations.
const (
	opCreateFunction   opID = "CreateFunction"
	opListFunctions    opID = "ListFunctions"
	opGetFunction      opID = "GetFunction"
	opUpdateFunction   opID = "UpdateFunction"
	opDeleteFunction   opID = "DeleteFunction"
	opDescribeFunction opID = "DescribeFunction"
	opPublishFunction  opID = "PublishFunction"
	opTestFunction     opID = "TestFunction"
)

// isFunctionPath reports whether p is under /function.
func isFunctionPath(p string) bool {
	return p == functionPrefix || strings.HasPrefix(p, functionPrefix+"/")
}

// functionOps maps the path below /function/{Name} ("" for the function
// itself) and the HTTP method to the operation they run.
//
//nolint:gochecknoglobals // static lookup table
var functionOps = map[string]map[string]opID{
	"":          {http.MethodGet: opGetFunction, http.MethodPut: opUpdateFunction, http.MethodDelete: opDeleteFunction},
	describeSeg: {http.MethodGet: opDescribeFunction},
	publishSeg:  {http.MethodPost: opPublishFunction},
	testSeg:     {http.MethodPost: opTestFunction},
}

// classifyFunction names the operations of /function[/{Name}[/describe|publish|test]].
func classifyFunction(method, tail string) (opID, opArgs) {
	if tail == "" {
		switch method {
		case http.MethodPost:
			return opCreateFunction, opArgs{}
		case http.MethodGet:
			return opListFunctions, opArgs{}
		default:
			return opUnknown, opArgs{fail: failMethod}
		}
	}

	name, sub, _ := strings.Cut(tail, "/")
	a := opArgs{id: name}

	ops, ok := functionOps[sub]
	if !ok {
		a.fail = failPath
		return opUnknown, a
	}

	if op, ok := ops[method]; ok {
		return op, a
	}

	a.fail = failMethod

	return opUnknown, a
}

// functionConfigXML is a <FunctionConfig>.
type functionConfigXML struct {
	Comment string   `xml:"Comment"`
	Runtime string   `xml:"Runtime"`
	KVS     []string `xml:"KeyValueStoreAssociations>Items>KeyValueStoreAssociation>KeyValueStoreARN"`
}

// functionRequest decodes a CreateFunctionRequest or UpdateFunctionRequest.
type functionRequest struct {
	Name   string            `xml:"Name"`
	Config functionConfigXML `xml:"FunctionConfig"`
	Code   string            `xml:"FunctionCode"`
}

type functionCreateRequest struct {
	XMLName xml.Name `xml:"CreateFunctionRequest"`
	functionRequest
}

type functionUpdateRequest struct {
	XMLName xml.Name `xml:"UpdateFunctionRequest"`
	functionRequest
}

type functionTestRequest struct {
	XMLName     xml.Name `xml:"TestFunctionRequest"`
	Stage       string   `xml:"Stage"`
	EventObject string   `xml:"EventObject"`
}

func (r *functionRequest) input() (*cfdriver.FunctionInput, error) {
	code, err := decodeBase64(r.Code)
	if err != nil {
		return nil, invalid("FunctionCode is not valid base64")
	}

	return &cfdriver.FunctionInput{
		Name: r.Name, Comment: r.Config.Comment, Runtime: r.Config.Runtime, KeyValueStoreARNs: trimStrings(r.Config.KVS), Code: code,
	}, nil
}

func decodeBase64(s string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(strings.Join(strings.Fields(s), ""))
}

func trimStrings(in []string) []string {
	out := make([]string, 0, len(in))

	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}

	return out
}

type kvsAssociationsXML struct {
	Quantity int      `xml:"Quantity"`
	Items    []string `xml:"Items>KeyValueStoreAssociation>KeyValueStoreARN"`
}

type functionConfigOut struct {
	Comment string              `xml:"Comment"`
	Runtime string              `xml:"Runtime"`
	KVS     *kvsAssociationsXML `xml:"KeyValueStoreAssociations"`
}

type functionMetadataXML struct {
	FunctionARN      string `xml:"FunctionARN"`
	Stage            string `xml:"Stage"`
	CreatedTime      string `xml:"CreatedTime,omitempty"`
	LastModifiedTime string `xml:"LastModifiedTime"`
}

type functionSummaryXML struct {
	XMLName  xml.Name            `xml:"FunctionSummary"`
	Xmlns    string              `xml:"xmlns,attr,omitempty"`
	Name     string              `xml:"Name"`
	Status   string              `xml:"Status"`
	Config   functionConfigOut   `xml:"FunctionConfig"`
	Metadata functionMetadataXML `xml:"FunctionMetadata"`
}

func toFunctionXML(f *cfdriver.Function, ns string) functionSummaryXML {
	cfg := functionConfigOut{Comment: f.Comment, Runtime: f.Runtime}
	if len(f.KeyValueStoreARNs) > 0 {
		cfg.KVS = &kvsAssociationsXML{Quantity: len(f.KeyValueStoreARNs), Items: f.KeyValueStoreARNs}
	}

	return functionSummaryXML{
		Xmlns: ns, Name: f.Name, Status: f.Status, Config: cfg,
		Metadata: functionMetadataXML{
			FunctionARN: f.ARN, Stage: f.Stage, CreatedTime: isoTime(f.CreatedTime), LastModifiedTime: isoTime(f.LastModifiedTime),
		},
	}
}

// serveFunction runs op when it is a CloudFront Functions operation.
func (h *Handler) serveFunction(w http.ResponseWriter, r *http.Request, op opID, name string) bool {
	switch op {
	case opCreateFunction:
		h.createFunction(w, r)
	case opListFunctions:
		h.listFunctions(w, r)
	case opGetFunction:
		h.getFunction(w, r, name)
	case opDescribeFunction:
		h.describeFunction(w, r, name)
	case opUpdateFunction:
		h.updateFunction(w, r, name)
	case opDeleteFunction:
		h.deleteFunction(w, r, name)
	case opPublishFunction:
		h.publishFunction(w, r, name)
	case opTestFunction:
		h.testFunction(w, r, name)
	default:
		return false
	}

	return true
}

func (h *Handler) createFunction(w http.ResponseWriter, r *http.Request) {
	var req functionCreateRequest
	if !decodeXML(w, r, &req) {
		return
	}

	in, err := req.input()
	if err != nil {
		writeErr(w, err)
		return
	}

	f, err := h.cf.CreateFunction(r.Context(), in)
	if err != nil {
		writeErr(w, err)
		return
	}

	w.Header().Set("ETag", f.ETag)
	w.Header().Set("Location", functionPrefix+"/"+f.Name)
	wire.WriteXML(w, http.StatusCreated, toFunctionXML(f, xmlns))
}

func (h *Handler) describeFunction(w http.ResponseWriter, r *http.Request, name string) {
	f, err := h.cf.DescribeFunction(r.Context(), name, r.URL.Query().Get("Stage"))
	if err != nil {
		writeErr(w, err)
		return
	}

	w.Header().Set("ETag", f.ETag)
	wire.WriteXML(w, http.StatusOK, toFunctionXML(f, xmlns))
}

func (h *Handler) getFunction(w http.ResponseWriter, r *http.Request, name string) {
	f, err := h.cf.DescribeFunction(r.Context(), name, r.URL.Query().Get("Stage"))
	if err != nil {
		writeErr(w, err)
		return
	}

	w.Header().Set("ETag", f.ETag)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(f.Code) //nolint:gosec // opaque octet-stream function code, never rendered as HTML
}

func (h *Handler) updateFunction(w http.ResponseWriter, r *http.Request, name string) {
	var req functionUpdateRequest
	if !decodeXML(w, r, &req) {
		return
	}

	in, err := req.input()
	if err != nil {
		writeErr(w, err)
		return
	}

	f, err := h.cf.UpdateFunction(r.Context(), name, ifMatch(r), in)
	if err != nil {
		writeErr(w, err)
		return
	}

	w.Header().Set("ETag", f.ETag)
	// The UpdateFunction output binds its ETag to a header spelled "ETtag" in the
	// service model, and Terraform's publish step reads it from there.
	w.Header().Set("ETtag", f.ETag)
	wire.WriteXML(w, http.StatusOK, toFunctionXML(f, xmlns))
}

func (h *Handler) deleteFunction(w http.ResponseWriter, r *http.Request, name string) {
	if err := h.cf.DeleteFunction(r.Context(), name, ifMatch(r)); err != nil {
		writeErr(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) publishFunction(w http.ResponseWriter, r *http.Request, name string) {
	f, err := h.cf.PublishFunction(r.Context(), name, ifMatch(r))
	if err != nil {
		writeErr(w, err)
		return
	}

	w.Header().Set("ETag", f.ETag)
	wire.WriteXML(w, http.StatusOK, toFunctionXML(f, xmlns))
}

func (h *Handler) testFunction(w http.ResponseWriter, r *http.Request, name string) {
	var req functionTestRequest
	if !decodeXML(w, r, &req) {
		return
	}

	event, err := decodeBase64(req.EventObject)
	if err != nil {
		writeErr(w, invalid("EventObject is not valid base64"))
		return
	}

	err = h.cf.TestFunction(r.Context(), name, ifMatch(r), req.Stage, event)
	if err == nil {
		err = cfdriver.ErrTestFunctionFailed
	}

	writeErr(w, err)
}

type functionListXML struct {
	XMLName    xml.Name             `xml:"FunctionList"`
	Xmlns      string               `xml:"xmlns,attr"`
	NextMarker string               `xml:"NextMarker,omitempty"`
	MaxItems   int                  `xml:"MaxItems"`
	Quantity   int                  `xml:"Quantity"`
	Items      []functionSummaryXML `xml:"Items>FunctionSummary"`
}

func (h *Handler) listFunctions(w http.ResponseWriter, r *http.Request) {
	maxItems, marker, ok := pageParams(w, r)
	if !ok {
		return
	}

	items, next, err := h.cf.ListFunctions(r.Context(), r.URL.Query().Get("Stage"), marker, maxItems)
	if err != nil {
		writeErr(w, err)
		return
	}

	resp := functionListXML{Xmlns: xmlns, NextMarker: next, MaxItems: maxItems, Quantity: len(items)}
	for i := range items {
		resp.Items = append(resp.Items, toFunctionXML(&items[i], ""))
	}

	wire.WriteXML(w, http.StatusOK, resp)
}
