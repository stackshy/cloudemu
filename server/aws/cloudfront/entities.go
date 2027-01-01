package cloudfront

import (
	"encoding/xml"
	"io"
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	cfdriver "github.com/stackshy/cloudemu/v2/services/cloudfront/driver"
)

// itemsElem is the name of the list wrapper element of a list response.
const itemsElem = "Items"

// entitySpec describes one of the origin access identity, public key and key
// group resources on the wire. They share one driver API and one set of
// handlers; the spec supplies what differs.
type entitySpec struct {
	kind string
	// seg is the REST path below /2020-05-31.
	seg string
	// name and plural build the operation names: Create<name>, List<plural>, ...
	name, plural string
	// arnPrefix is the resource part of the entity ARN.
	arnPrefix string
	// updateOnConfig is true when Update is PUT on /{id}/config, false when it
	// is PUT on /{id}.
	updateOnConfig bool
	// listsMarker is true when the list reports Marker and IsTruncated.
	listsMarker bool
	decode      func(body []byte) (*cfdriver.EntityInput, error)
	config      func(e *cfdriver.Entity, ns string) any
	doc         func(e *cfdriver.Entity, ns string) any
	summary     func(e *cfdriver.Entity) any
}

//nolint:gochecknoglobals // static lookup table
var entitySpecs = []entitySpec{
	{
		kind: cfdriver.EntityOriginAccessIdentity, seg: "origin-access-identity/cloudfront",
		name: "CloudFrontOriginAccessIdentity", plural: "CloudFrontOriginAccessIdentities",
		arnPrefix: "origin-access-identity/", updateOnConfig: true, listsMarker: true,
		decode: decodeOAI, config: oaiConfig, doc: oaiDoc, summary: oaiSummary,
	},
	{
		kind: cfdriver.EntityPublicKey, seg: "public-key", name: "PublicKey", plural: "PublicKeys",
		arnPrefix: "public-key/", updateOnConfig: true,
		decode: decodePublicKey, config: publicKeyConfig, doc: publicKeyDoc, summary: publicKeySummary,
	},
	{
		kind: cfdriver.EntityKeyGroup, seg: "key-group", name: "KeyGroup", plural: "KeyGroups",
		arnPrefix: "key-group/",
		decode:    decodeKeyGroup, config: keyGroupConfig, doc: keyGroupDoc, summary: keyGroupSummary,
	},
}

// opName returns the operation a verb runs on this entity kind.
func (s *entitySpec) opName(verb string) opID {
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

// entityOp resolves an operation name to its entity kind and verb.
func entityOp(op opID) (*entitySpec, string, bool) {
	for i := range entitySpecs {
		for _, v := range policyVerbs {
			if entitySpecs[i].opName(v) == op {
				return &entitySpecs[i], v, true
			}
		}
	}

	return nil, "", false
}

// entitySpecFor returns the entity kind served at path p, and the path below its root.
func entitySpecFor(p string) (*entitySpec, string, bool) {
	for i := range entitySpecs {
		root := apiPrefix + "/" + entitySpecs[i].seg
		if p == root || strings.HasPrefix(p, root+"/") {
			return &entitySpecs[i], strings.Trim(strings.TrimPrefix(p, root), "/"), true
		}
	}

	return nil, "", false
}

// classifyEntity names the operations of /<seg>[/{Id}[/config]].
func classifyEntity(s *entitySpec, method, tail string) (opID, opArgs) {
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
		ops = map[string]opID{http.MethodGet: s.opName(verbGet), http.MethodDelete: s.opName(verbDelete)}
		if !s.updateOnConfig {
			ops[http.MethodPut] = s.opName(verbUpdate)
		}
	case len(segs) == 2 && segs[1] == configSeg:
		ops = map[string]opID{http.MethodGet: s.opName(verbGetConfig)}
		if s.updateOnConfig {
			ops[http.MethodPut] = s.opName(verbUpdate)
		}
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

// serveEntity runs op when it is an entity operation.
func (h *Handler) serveEntity(w http.ResponseWriter, r *http.Request, op opID, id string) bool {
	s, verb, ok := entityOp(op)
	if !ok {
		return false
	}

	switch verb {
	case verbCreate:
		h.createEntity(w, r, s)
	case verbList:
		h.listEntities(w, r, s)
	case verbGet:
		h.getEntity(w, r, s, id, false)
	case verbGetConfig:
		h.getEntity(w, r, s, id, true)
	case verbUpdate:
		h.updateEntity(w, r, s, id)
	default:
		h.deleteEntity(w, r, s, id)
	}

	return true
}

func (*Handler) readEntity(w http.ResponseWriter, r *http.Request, s *entitySpec) (*cfdriver.EntityInput, bool) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeErr(w, cfdriver.ErrMalformedXML)
		return nil, false
	}

	in, err := s.decode(body)
	if err != nil {
		writeErr(w, err)
		return nil, false
	}

	return in, true
}

func (h *Handler) createEntity(w http.ResponseWriter, r *http.Request, s *entitySpec) {
	in, ok := h.readEntity(w, r, s)
	if !ok {
		return
	}

	e, err := h.cf.CreateEntity(r.Context(), s.kind, in)
	if err != nil {
		writeErr(w, err)
		return
	}

	w.Header().Set("ETag", e.ETag)
	w.Header().Set("Location", apiPrefix+"/"+s.seg+"/"+e.ID)
	wire.WriteXML(w, http.StatusCreated, s.doc(e, xmlns))
}

func (h *Handler) getEntity(w http.ResponseWriter, r *http.Request, s *entitySpec, id string, configOnly bool) {
	e, err := h.cf.GetEntity(r.Context(), s.kind, id)
	if err != nil {
		writeErr(w, err)
		return
	}

	w.Header().Set("ETag", e.ETag)

	if configOnly {
		wire.WriteXML(w, http.StatusOK, s.config(e, xmlns))
		return
	}

	wire.WriteXML(w, http.StatusOK, s.doc(e, xmlns))
}

func (h *Handler) updateEntity(w http.ResponseWriter, r *http.Request, s *entitySpec, id string) {
	in, ok := h.readEntity(w, r, s)
	if !ok {
		return
	}

	e, err := h.cf.UpdateEntity(r.Context(), s.kind, id, ifMatch(r), in)
	if err != nil {
		writeErr(w, err)
		return
	}

	w.Header().Set("ETag", e.ETag)
	wire.WriteXML(w, http.StatusOK, s.doc(e, xmlns))
}

func (h *Handler) deleteEntity(w http.ResponseWriter, r *http.Request, s *entitySpec, id string) {
	if err := h.cf.DeleteEntity(r.Context(), s.kind, id, ifMatch(r)); err != nil {
		writeErr(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// entityList is a <...List> response. Marker and IsTruncated are set only for
// the lists that report them.
type entityList struct {
	XMLName     xml.Name
	Xmlns       string   `xml:"xmlns,attr"`
	Marker      *string  `xml:"Marker"`
	NextMarker  string   `xml:"NextMarker,omitempty"`
	MaxItems    int      `xml:"MaxItems"`
	IsTruncated *bool    `xml:"IsTruncated"`
	Quantity    int      `xml:"Quantity"`
	Items       *rawElem `xml:"Items"`
}

func (h *Handler) listEntities(w http.ResponseWriter, r *http.Request, s *entitySpec) {
	maxItems, marker, ok := pageParams(w, r)
	if !ok {
		return
	}

	items, next, err := h.cf.ListEntities(r.Context(), s.kind, marker, maxItems)
	if err != nil {
		writeErr(w, err)
		return
	}

	resp := entityList{
		XMLName: xml.Name{Local: s.name + "List"}, Xmlns: xmlns, NextMarker: next, MaxItems: maxItems, Quantity: len(items),
	}

	if s.listsMarker {
		truncated := next != ""
		resp.Marker, resp.IsTruncated = &marker, &truncated
	}

	if len(items) > 0 {
		var inner []byte

		for i := range items {
			b, mErr := xml.Marshal(s.summary(&items[i]))
			if mErr != nil {
				writeErr(w, cerrors.New(cerrors.Internal, mErr.Error()))
				return
			}

			inner = append(inner, b...)
		}

		resp.Items = &rawElem{XMLName: xml.Name{Local: itemsElem}, Inner: inner}
	}

	wire.WriteXML(w, http.StatusOK, resp)
}

// pageParams reads the Marker and MaxItems query parameters of a list request,
// writing InvalidArgument for a MaxItems that is not a number.
func pageParams(w http.ResponseWriter, r *http.Request) (maxItems int, marker string, ok bool) {
	maxItems = listMaxItems

	if v := r.URL.Query().Get("MaxItems"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			writeErr(w, cerrors.New(cerrors.InvalidArgument, "MaxItems must be an integer"))
			return 0, "", false
		}

		maxItems = min(n, listMaxItems)
	}

	return maxItems, r.URL.Query().Get("Marker"), true
}

// origin access identity

type oaiConfigXML struct {
	XMLName         xml.Name `xml:"CloudFrontOriginAccessIdentityConfig"`
	Xmlns           string   `xml:"xmlns,attr,omitempty"`
	CallerReference string   `xml:"CallerReference"`
	Comment         string   `xml:"Comment"`
}

type oaiDocXML struct {
	XMLName           xml.Name     `xml:"CloudFrontOriginAccessIdentity"`
	Xmlns             string       `xml:"xmlns,attr,omitempty"`
	ID                string       `xml:"Id"`
	S3CanonicalUserID string       `xml:"S3CanonicalUserId"`
	Config            oaiConfigXML `xml:"CloudFrontOriginAccessIdentityConfig"`
}

type oaiSummaryXML struct {
	XMLName           xml.Name `xml:"CloudFrontOriginAccessIdentitySummary"`
	ID                string   `xml:"Id"`
	S3CanonicalUserID string   `xml:"S3CanonicalUserId"`
	Comment           string   `xml:"Comment"`
}

func decodeOAI(body []byte) (*cfdriver.EntityInput, error) {
	var c oaiConfigXML
	if err := decodeConfig(body, &c); err != nil {
		return nil, err
	}

	return &cfdriver.EntityInput{CallerReference: c.CallerReference, Comment: c.Comment}, nil
}

func oaiConfig(e *cfdriver.Entity, ns string) any {
	return oaiConfigXML{Xmlns: ns, CallerReference: e.CallerReference, Comment: e.Comment}
}

func oaiDoc(e *cfdriver.Entity, ns string) any {
	return oaiDocXML{
		Xmlns: ns, ID: e.ID, S3CanonicalUserID: e.S3CanonicalUserID,
		Config: oaiConfigXML{CallerReference: e.CallerReference, Comment: e.Comment},
	}
}

func oaiSummary(e *cfdriver.Entity) any {
	return oaiSummaryXML{ID: e.ID, S3CanonicalUserID: e.S3CanonicalUserID, Comment: e.Comment}
}

// public key

type publicKeyConfigXML struct {
	XMLName         xml.Name `xml:"PublicKeyConfig"`
	Xmlns           string   `xml:"xmlns,attr,omitempty"`
	CallerReference string   `xml:"CallerReference"`
	Name            string   `xml:"Name"`
	EncodedKey      string   `xml:"EncodedKey"`
	Comment         string   `xml:"Comment,omitempty"`
}

type publicKeyDocXML struct {
	XMLName     xml.Name           `xml:"PublicKey"`
	Xmlns       string             `xml:"xmlns,attr,omitempty"`
	ID          string             `xml:"Id"`
	CreatedTime string             `xml:"CreatedTime"`
	Config      publicKeyConfigXML `xml:"PublicKeyConfig"`
}

type publicKeySummaryXML struct {
	XMLName     xml.Name `xml:"PublicKeySummary"`
	ID          string   `xml:"Id"`
	Name        string   `xml:"Name"`
	CreatedTime string   `xml:"CreatedTime"`
	EncodedKey  string   `xml:"EncodedKey"`
	Comment     string   `xml:"Comment,omitempty"`
}

func decodePublicKey(body []byte) (*cfdriver.EntityInput, error) {
	var c publicKeyConfigXML
	if err := decodeConfig(body, &c); err != nil {
		return nil, err
	}

	return &cfdriver.EntityInput{
		CallerReference: c.CallerReference, Name: c.Name, EncodedKey: c.EncodedKey, Comment: c.Comment,
	}, nil
}

func publicKeyConfigOf(e *cfdriver.Entity, ns string) publicKeyConfigXML {
	return publicKeyConfigXML{
		Xmlns: ns, CallerReference: e.CallerReference, Name: e.Name, EncodedKey: e.EncodedKey, Comment: e.Comment,
	}
}

func publicKeyConfig(e *cfdriver.Entity, ns string) any { return publicKeyConfigOf(e, ns) }

func publicKeyDoc(e *cfdriver.Entity, ns string) any {
	return publicKeyDocXML{Xmlns: ns, ID: e.ID, CreatedTime: isoTime(e.CreatedTime), Config: publicKeyConfigOf(e, "")}
}

func publicKeySummary(e *cfdriver.Entity) any {
	return publicKeySummaryXML{
		ID: e.ID, Name: e.Name, CreatedTime: isoTime(e.CreatedTime), EncodedKey: e.EncodedKey, Comment: e.Comment,
	}
}

// key group

type keyGroupConfigXML struct {
	XMLName xml.Name `xml:"KeyGroupConfig"`
	Xmlns   string   `xml:"xmlns,attr,omitempty"`
	Name    string   `xml:"Name"`
	Items   []string `xml:"Items>PublicKey"`
	Comment string   `xml:"Comment,omitempty"`
}

type keyGroupDocXML struct {
	XMLName          xml.Name          `xml:"KeyGroup"`
	Xmlns            string            `xml:"xmlns,attr,omitempty"`
	ID               string            `xml:"Id"`
	LastModifiedTime string            `xml:"LastModifiedTime"`
	Config           keyGroupConfigXML `xml:"KeyGroupConfig"`
}

type keyGroupSummaryXML struct {
	XMLName  xml.Name       `xml:"KeyGroupSummary"`
	KeyGroup keyGroupDocXML `xml:"KeyGroup"`
}

func decodeKeyGroup(body []byte) (*cfdriver.EntityInput, error) {
	var c keyGroupConfigXML
	if err := decodeConfig(body, &c); err != nil {
		return nil, err
	}

	return &cfdriver.EntityInput{Name: c.Name, Members: c.Items, Comment: c.Comment}, nil
}

func keyGroupConfigOf(e *cfdriver.Entity, ns string) keyGroupConfigXML {
	return keyGroupConfigXML{Xmlns: ns, Name: e.Name, Items: e.Members, Comment: e.Comment}
}

func keyGroupConfig(e *cfdriver.Entity, ns string) any { return keyGroupConfigOf(e, ns) }

func keyGroupDoc(e *cfdriver.Entity, ns string) any { return keyGroupDocOf(e, ns) }

func keyGroupDocOf(e *cfdriver.Entity, ns string) keyGroupDocXML {
	return keyGroupDocXML{Xmlns: ns, ID: e.ID, LastModifiedTime: isoTime(e.LastModifiedTime), Config: keyGroupConfigOf(e, "")}
}

func keyGroupSummary(e *cfdriver.Entity) any {
	return keyGroupSummaryXML{KeyGroup: keyGroupDocOf(e, "")}
}
