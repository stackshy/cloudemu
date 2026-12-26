package cloudfront

import (
	"context"
	"encoding/xml"
	"io"
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	cfdriver "github.com/stackshy/cloudemu/v2/services/cloudfront/driver"
)

// policyAPI is the driver surface of one policy kind.
type policyAPI struct {
	create func(ctx context.Context, in *cfdriver.PolicyInput) (*cfdriver.Policy, error)
	get    func(ctx context.Context, id string) (*cfdriver.Policy, error)
	update func(ctx context.Context, id, ifMatch string, in *cfdriver.PolicyInput) (*cfdriver.Policy, error)
	del    func(ctx context.Context, id, ifMatch string) error
	list   func(ctx context.Context, policyType, marker string, maxItems int) ([]cfdriver.Policy, string, error)
}

// policySpec describes one policy kind on the wire.
type policySpec struct {
	// seg is the REST path segment under /2020-05-31.
	seg string
	// name and plural build the operation names: Create<name>, List<plural>, ...
	name, plural string
	// arnPrefix is the resource part of the policy ARN.
	arnPrefix string
	// canon validates a config body and renders it as stored.
	canon func(body []byte) (*cfdriver.PolicyInput, error)
	api   func(cf cfdriver.CloudFront) policyAPI
}

//nolint:gochecknoglobals // static lookup table
var policySpecs = []policySpec{
	{
		seg: "cache-policy", name: "CachePolicy", plural: "CachePolicies", arnPrefix: "cache-policy/",
		canon: canonCachePolicy,
		api: func(cf cfdriver.CloudFront) policyAPI {
			return policyAPI{cf.CreateCachePolicy, cf.GetCachePolicy, cf.UpdateCachePolicy, cf.DeleteCachePolicy, cf.ListCachePolicies}
		},
	},
	{
		seg: "origin-request-policy", name: "OriginRequestPolicy", plural: "OriginRequestPolicies",
		arnPrefix: "origin-request-policy/", canon: canonOriginRequestPolicy,
		api: func(cf cfdriver.CloudFront) policyAPI {
			return policyAPI{
				cf.CreateOriginRequestPolicy, cf.GetOriginRequestPolicy, cf.UpdateOriginRequestPolicy,
				cf.DeleteOriginRequestPolicy, cf.ListOriginRequestPolicies,
			}
		},
	},
	{
		seg: "response-headers-policy", name: "ResponseHeadersPolicy", plural: "ResponseHeadersPolicies",
		arnPrefix: "response-headers-policy/", canon: canonResponseHeadersPolicy,
		api: func(cf cfdriver.CloudFront) policyAPI {
			return policyAPI{
				cf.CreateResponseHeadersPolicy, cf.GetResponseHeadersPolicy, cf.UpdateResponseHeadersPolicy,
				cf.DeleteResponseHeadersPolicy, cf.ListResponseHeadersPolicies,
			}
		},
	},
}

// Policy operation verbs.
const (
	verbCreate    = "create"
	verbList      = "list"
	verbGet       = "get"
	verbGetConfig = "getConfig"
	verbUpdate    = "update"
	verbDelete    = "delete"
)

// opName returns the operation a verb runs on this policy kind.
func (s *policySpec) opName(verb string) opID {
	switch verb {
	case verbCreate:
		return "Create" + s.name
	case verbList:
		return "List" + s.plural
	case verbGet:
		return "Get" + s.name
	case verbGetConfig:
		return "Get" + s.name + "Config"
	case verbUpdate:
		return "Update" + s.name
	default:
		return "Delete" + s.name
	}
}

// policyVerbs is every policy verb, for resolving an operation name.
//
//nolint:gochecknoglobals // static lookup table
var policyVerbs = []string{verbCreate, verbList, verbGet, verbGetConfig, verbUpdate, verbDelete}

// policyOp resolves an operation name to its policy kind and verb.
func policyOp(op opID) (*policySpec, string, bool) {
	for i := range policySpecs {
		for _, v := range policyVerbs {
			if policySpecs[i].opName(v) == op {
				return &policySpecs[i], v, true
			}
		}
	}

	return nil, "", false
}

// policySpecFor returns the policy kind served at path p, and the path below
// its root.
func policySpecFor(p string) (*policySpec, string, bool) {
	for i := range policySpecs {
		root := apiPrefix + "/" + policySpecs[i].seg
		if p == root || strings.HasPrefix(p, root+"/") {
			return &policySpecs[i], strings.Trim(strings.TrimPrefix(p, root), "/"), true
		}
	}

	return nil, "", false
}

// classifyPolicy names the operations of /<seg>[/{Id}[/config]]: Update is PUT on
// the policy itself, and only Get has a /config form.
func classifyPolicy(s *policySpec, method, tail string) (opID, opArgs) {
	if tail == "" {
		switch method {
		case http.MethodPost:
			return s.opName(verbCreate), opArgs{}
		case http.MethodGet:
			return s.opName(verbList), opArgs{}
		default:
			return opUnknown, opArgs{fail: failMethod}
		}
	}

	segs := strings.Split(tail, "/")
	a := opArgs{id: segs[0]}

	var ops map[string]opID

	switch {
	case len(segs) == 1:
		ops = map[string]opID{
			http.MethodGet: s.opName(verbGet), http.MethodPut: s.opName(verbUpdate), http.MethodDelete: s.opName(verbDelete),
		}
	case len(segs) == 2 && segs[1] == configSeg:
		ops = map[string]opID{http.MethodGet: s.opName(verbGetConfig)}
	default:
		a.fail = failPath
		return opUnknown, a
	}

	if op, ok := ops[method]; ok {
		return op, a
	}

	a.fail = failMethod

	return opUnknown, a
}

// rawElem is an element whose inner XML is written as given. Its name is set
// at runtime through XMLName.
type rawElem struct {
	XMLName xml.Name
	Inner   []byte `xml:",innerxml"`
}

// policyDoc is a <CachePolicy>, <OriginRequestPolicy> or <ResponseHeadersPolicy>.
type policyDoc struct {
	XMLName      xml.Name
	Xmlns        string `xml:"xmlns,attr,omitempty"`
	ID           string `xml:"Id"`
	LastModified string `xml:"LastModifiedTime"`
	Config       rawElem
}

func (s *policySpec) doc(p *cfdriver.Policy, withNS bool) policyDoc {
	d := policyDoc{
		XMLName:      xml.Name{Local: s.name},
		ID:           p.ID,
		LastModified: isoTime(p.LastModifiedTime),
		Config:       rawElem{XMLName: xml.Name{Local: s.name + "Config"}, Inner: p.ConfigXML},
	}

	if withNS {
		d.Xmlns = xmlns
	}

	return d
}

// policySummary is a list entry: <XSummary><Type/><X>...</X></XSummary>.
type policySummary struct {
	XMLName xml.Name
	Type    string `xml:"Type"`
	Policy  policyDoc
}

// policyList is a <CachePolicyList>, <OriginRequestPolicyList> or
// <ResponseHeadersPolicyList>.
type policyList struct {
	XMLName    xml.Name
	Xmlns      string   `xml:"xmlns,attr"`
	Items      *rawElem `xml:"Items"`
	MaxItems   int      `xml:"MaxItems"`
	NextMarker string   `xml:"NextMarker,omitempty"`
	Quantity   int      `xml:"Quantity"`
}

// servePolicy runs op when it is a policy operation.
func (h *Handler) servePolicy(w http.ResponseWriter, r *http.Request, op opID, id string) bool {
	s, verb, ok := policyOp(op)
	if !ok {
		return false
	}

	api := s.api(h.cf)

	switch verb {
	case verbCreate:
		h.createPolicy(w, r, s, &api)
	case verbList:
		h.listPolicies(w, r, s, &api)
	case verbGet:
		h.getPolicy(w, r, s, &api, id, false)
	case verbGetConfig:
		h.getPolicy(w, r, s, &api, id, true)
	case verbUpdate:
		h.updatePolicy(w, r, s, &api, id)
	default:
		h.deletePolicy(w, r, &api, id)
	}

	return true
}

// readConfig reads the request body and validates it as the policy's config.
func readConfig(w http.ResponseWriter, r *http.Request, s *policySpec) (*cfdriver.PolicyInput, bool) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeErr(w, errMalformedXML)
		return nil, false
	}

	in, err := s.canon(body)
	if err != nil {
		writeErr(w, err)
		return nil, false
	}

	return in, true
}

func (*Handler) createPolicy(w http.ResponseWriter, r *http.Request, s *policySpec, api *policyAPI) {
	in, ok := readConfig(w, r, s)
	if !ok {
		return
	}

	p, err := api.create(r.Context(), in)
	if err != nil {
		writeErr(w, err)
		return
	}

	w.Header().Set("ETag", p.ETag)
	w.Header().Set("Location", apiPrefix+"/"+s.seg+"/"+p.ID)
	wire.WriteXML(w, http.StatusCreated, s.doc(p, true))
}

func (*Handler) getPolicy(w http.ResponseWriter, r *http.Request, s *policySpec, api *policyAPI, id string, configOnly bool) {
	p, err := api.get(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}

	w.Header().Set("ETag", p.ETag)

	if configOnly {
		cfg := rawElemNS{XMLName: xml.Name{Local: s.name + "Config"}, Xmlns: xmlns, Inner: p.ConfigXML}
		wire.WriteXML(w, http.StatusOK, cfg)

		return
	}

	wire.WriteXML(w, http.StatusOK, s.doc(p, true))
}

// rawElemNS is rawElem with the CloudFront namespace, for a response root.
type rawElemNS struct {
	XMLName xml.Name
	Xmlns   string `xml:"xmlns,attr"`
	Inner   []byte `xml:",innerxml"`
}

func (*Handler) updatePolicy(w http.ResponseWriter, r *http.Request, s *policySpec, api *policyAPI, id string) {
	in, ok := readConfig(w, r, s)
	if !ok {
		return
	}

	p, err := api.update(r.Context(), id, ifMatch(r), in)
	if err != nil {
		writeErr(w, err)
		return
	}

	w.Header().Set("ETag", p.ETag)
	wire.WriteXML(w, http.StatusOK, s.doc(p, true))
}

func (*Handler) deletePolicy(w http.ResponseWriter, r *http.Request, api *policyAPI, id string) {
	if err := api.del(r.Context(), id, ifMatch(r)); err != nil {
		writeErr(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (*Handler) listPolicies(w http.ResponseWriter, r *http.Request, s *policySpec, api *policyAPI) {
	q := r.URL.Query()
	maxItems := listMaxItems

	if v := q.Get("MaxItems"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			writeErr(w, cerrors.New(cerrors.InvalidArgument, "MaxItems must be an integer"))
			return
		}

		maxItems = min(n, listMaxItems)
	}

	items, next, err := api.list(r.Context(), q.Get("Type"), q.Get("Marker"), maxItems)
	if err != nil {
		writeErr(w, err)
		return
	}

	resp := policyList{
		XMLName:    xml.Name{Local: s.name + "List"},
		Xmlns:      xmlns,
		MaxItems:   maxItems,
		NextMarker: next,
		Quantity:   len(items),
	}

	if len(items) > 0 {
		inner, mErr := marshalSummaries(s, items)
		if mErr != nil {
			writeErr(w, cerrors.New(cerrors.Internal, mErr.Error()))
			return
		}

		resp.Items = &rawElem{XMLName: xml.Name{Local: itemsElem}, Inner: inner}
	}

	wire.WriteXML(w, http.StatusOK, resp)
}

// marshalSummaries renders the <XSummary> entries of a list page.
func marshalSummaries(s *policySpec, items []cfdriver.Policy) ([]byte, error) {
	var out []byte

	for i := range items {
		kind := cfdriver.PolicyTypeCustom
		if items[i].Managed {
			kind = cfdriver.PolicyTypeManaged
		}

		b, err := xml.Marshal(policySummary{
			XMLName: xml.Name{Local: s.name + "Summary"},
			Type:    kind,
			Policy:  s.doc(&items[i], false),
		})
		if err != nil {
			return nil, err
		}

		out = append(out, b...)
	}

	return out, nil
}
