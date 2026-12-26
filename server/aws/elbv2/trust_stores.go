package elbv2

import (
	"encoding/xml"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

// Trust store operations (mutual TLS) and GetResourcePolicy.
const (
	opCreateTrustStore             = "CreateTrustStore"
	opDescribeTrustStores          = "DescribeTrustStores"
	opModifyTrustStore             = "ModifyTrustStore"
	opDeleteTrustStore             = "DeleteTrustStore"
	opGetTrustStoreBundle          = "GetTrustStoreCaCertificatesBundle"
	opAddTrustStoreRevocations     = "AddTrustStoreRevocations"
	opRemoveTrustStoreRevocations  = "RemoveTrustStoreRevocations"
	opDescribeTrustStoreRevocation = "DescribeTrustStoreRevocations"
	opGetTrustStoreRevocation      = "GetTrustStoreRevocationContent"
	opDescribeTrustStoreAssoc      = "DescribeTrustStoreAssociations"
	opDeleteSharedTrustStoreAssoc  = "DeleteSharedTrustStoreAssociation"
	opGetResourcePolicy            = "GetResourcePolicy"
)

// formTrue and schemeHTTPS are wire literals used by the handlers.
const (
	formTrue    = "true"
	schemeHTTPS = "https"
)

type trustStoreXML struct {
	Name                   string `xml:"Name"`
	TrustStoreArn          string `xml:"TrustStoreArn"`
	Status                 string `xml:"Status"`
	NumberOfCaCertificates int    `xml:"NumberOfCaCertificates"`
	TotalRevokedEntries    int64  `xml:"TotalRevokedEntries"`
}

type trustStoresResult struct {
	TrustStores struct {
		Member []trustStoreXML `xml:"member"`
	} `xml:"TrustStores"`
	NextMarker string `xml:"NextMarker,omitempty"`
}

type revocationXML struct {
	TrustStoreArn          string `xml:"TrustStoreArn"`
	RevocationID           int64  `xml:"RevocationId"`
	RevocationType         string `xml:"RevocationType"`
	NumberOfRevokedEntries int64  `xml:"NumberOfRevokedEntries"`
}

type revocationsResult struct {
	TrustStoreRevocations struct {
		Member []revocationXML `xml:"member"`
	} `xml:"TrustStoreRevocations"`
	NextMarker string `xml:"NextMarker,omitempty"`
}

func writeResult(w http.ResponseWriter, op string, inner any) {
	awsquery.WriteXMLResponse(w, struct {
		XMLName  xml.Name
		Xmlns    string           `xml:"xmlns,attr"`
		Result   resultEnvelope   `xml:""`
		Metadata responseMetadata `xml:"ResponseMetadata"`
	}{
		XMLName:  xml.Name{Local: op + "Response"},
		Xmlns:    Namespace,
		Result:   resultEnvelope{XMLName: xml.Name{Local: op + "Result"}, Body: inner},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

// resultEnvelope renders <OpResult> around an arbitrary struct's fields.
type resultEnvelope struct {
	XMLName xml.Name
	Body    any
}

// MarshalXML writes the body's fields inside the result element.
func (e resultEnvelope) MarshalXML(enc *xml.Encoder, _ xml.StartElement) error {
	start := xml.StartElement{Name: e.XMLName}

	if e.Body != nil {
		return enc.EncodeElement(e.Body, start)
	}

	if err := enc.EncodeToken(start); err != nil {
		return err
	}

	return enc.EncodeToken(start.End())
}

func (h *Handler) trustStoreManager(w http.ResponseWriter, op string) (lbdriver.TrustStoreManager, bool) {
	ts, ok := h.lb.(lbdriver.TrustStoreManager)
	if !ok {
		writeUnsupported(w, op)
	}

	return ts, ok
}

func toTrustStoreXML(ts *lbdriver.TrustStore) trustStoreXML {
	return trustStoreXML{
		Name: ts.Name, TrustStoreArn: ts.ARN, Status: ts.Status,
		NumberOfCaCertificates: ts.NumberOfCACertificates, TotalRevokedEntries: ts.TotalRevokedEntries,
	}
}

func trustStoreResultOf(stores ...lbdriver.TrustStore) trustStoresResult {
	var res trustStoresResult

	for i := range stores {
		res.TrustStores.Member = append(res.TrustStores.Member, toTrustStoreXML(&stores[i]))
	}

	return res
}

func (h *Handler) createTrustStore(w http.ResponseWriter, r *http.Request) {
	ts, ok := h.trustStoreManager(w, opCreateTrustStore)
	if !ok {
		return
	}

	form := r.Form
	if dup := duplicateTagKey(form, "Tags.member"); dup != "" {
		writeCoded(w, "DuplicateTagKeys", "Tag key '"+dup+"' was specified more than once")
		return
	}

	src := lbdriver.BundleSource{
		Bucket:  form.Get("CaCertificatesBundleS3Bucket"),
		Key:     form.Get("CaCertificatesBundleS3Key"),
		Version: form.Get("CaCertificatesBundleS3ObjectVersion"),
	}

	created, err := ts.CreateTrustStore(r.Context(), form.Get("Name"), src, awsquery.FlatTags(form, "Tags.member"))
	if err != nil {
		writeErr(w, err)
		return
	}

	writeResult(w, opCreateTrustStore, trustStoreResultOf(*created))
}

func (h *Handler) describeTrustStores(w http.ResponseWriter, r *http.Request) {
	ts, ok := h.trustStoreManager(w, opDescribeTrustStores)
	if !ok {
		return
	}

	pageSize, ok := pageSizeOrErr(w, r)
	if !ok {
		return
	}

	stores, err := ts.DescribeTrustStores(r.Context(),
		awsquery.ListStrings(r.Form, "TrustStoreArns.member"), awsquery.ListStrings(r.Form, "Names.member"))
	if err != nil {
		writeErr(w, err)
		return
	}

	start, end, next, err := pageWindow(r.Form.Get("Marker"), pageSize, len(stores))
	if err != nil {
		writeErr(w, err)
		return
	}

	res := trustStoreResultOf(stores[start:end]...)
	res.NextMarker = next

	writeResult(w, opDescribeTrustStores, res)
}

func (h *Handler) modifyTrustStore(w http.ResponseWriter, r *http.Request) {
	ts, ok := h.trustStoreManager(w, opModifyTrustStore)
	if !ok {
		return
	}

	form := r.Form
	src := lbdriver.BundleSource{
		Bucket:  form.Get("CaCertificatesBundleS3Bucket"),
		Key:     form.Get("CaCertificatesBundleS3Key"),
		Version: form.Get("CaCertificatesBundleS3ObjectVersion"),
	}

	out, err := ts.ModifyTrustStore(r.Context(), form.Get("TrustStoreArn"), src)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeResult(w, opModifyTrustStore, trustStoreResultOf(*out))
}

func (h *Handler) deleteTrustStore(w http.ResponseWriter, r *http.Request) {
	ts, ok := h.trustStoreManager(w, opDeleteTrustStore)
	if !ok {
		return
	}

	if err := ts.DeleteTrustStore(r.Context(), r.Form.Get("TrustStoreArn")); err != nil {
		writeErr(w, err)
		return
	}

	writeResult(w, opDeleteTrustStore, nil)
}

// objectLocation builds a URL for a stored S3 object on the endpoint the request
// arrived on, pinned to the version that was read. Real ELBv2 returns a
// presigned S3 URL; cloudemu serves S3 on the same endpoint, path-style.
func objectLocation(r *http.Request, obj *lbdriver.StoredObject) string {
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == schemeHTTPS {
		scheme = schemeHTTPS
	}

	u := url.URL{Scheme: scheme, Host: r.Host, Path: "/" + obj.Bucket + "/" + obj.Key}
	if obj.Version != "" && obj.Version != "null" {
		u.RawQuery = url.Values{"versionId": {obj.Version}}.Encode()
	}

	return u.String()
}

type locationResult struct {
	Location string `xml:"Location"`
}

func (h *Handler) getTrustStoreBundle(w http.ResponseWriter, r *http.Request) {
	ts, ok := h.trustStoreManager(w, opGetTrustStoreBundle)
	if !ok {
		return
	}

	obj, err := ts.GetTrustStoreBundle(r.Context(), r.Form.Get("TrustStoreArn"))
	if err != nil {
		writeErr(w, err)
		return
	}

	writeResult(w, opGetTrustStoreBundle, locationResult{Location: objectLocation(r, obj)})
}

func (h *Handler) addTrustStoreRevocations(w http.ResponseWriter, r *http.Request) {
	ts, ok := h.trustStoreManager(w, opAddTrustStoreRevocations)
	if !ok {
		return
	}

	var srcs []lbdriver.BundleSource

	for _, i := range awsquery.CollectIndices(r.Form, "RevocationContents.member") {
		p := "RevocationContents.member." + strconv.Itoa(i) + "."

		if t := r.Form.Get(p + "RevocationType"); t != "" && t != "CRL" {
			writeErr(w, cerrors.Newf(cerrors.InvalidArgument, "RevocationType '%s' must be CRL", t))
			return
		}

		srcs = append(srcs, lbdriver.BundleSource{
			Bucket: r.Form.Get(p + "S3Bucket"), Key: r.Form.Get(p + "S3Key"), Version: r.Form.Get(p + "S3ObjectVersion"),
		})
	}

	if len(srcs) == 0 {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, "RevocationContents must contain at least one revocation file"))
		return
	}

	revs, err := ts.AddTrustStoreRevocations(r.Context(), r.Form.Get("TrustStoreArn"), srcs)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeResult(w, opAddTrustStoreRevocations, revocationsResultOf(revs, ""))
}

func revocationsResultOf(revs []lbdriver.TrustStoreRevocation, next string) revocationsResult {
	var res revocationsResult

	for _, rv := range revs {
		res.TrustStoreRevocations.Member = append(res.TrustStoreRevocations.Member, revocationXML{
			TrustStoreArn: rv.TrustStoreARN, RevocationID: rv.ID, RevocationType: rv.Type,
			NumberOfRevokedEntries: rv.NumberOfRevokedEntries,
		})
	}

	res.NextMarker = next

	return res
}

// parseRevocationID parses one revocation id (a Long in the API model).
func parseRevocationID(name, raw string) (int64, error) {
	n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil {
		return 0, cerrors.Newf(cerrors.InvalidArgument, "%s '%s' is not a valid revocation id", name, raw)
	}

	return n, nil
}

// revocationIDs parses the RevocationIds.member list, which RemoveTrustStoreRevocations
// requires and DescribeTrustStoreRevocations treats as an optional filter.
func revocationIDs(r *http.Request, required bool) ([]int64, error) {
	raw := awsquery.ListStrings(r.Form, "RevocationIds.member")
	if len(raw) == 0 && required {
		return nil, cerrors.New(cerrors.InvalidArgument, "RevocationIds must contain at least one revocation id")
	}

	ids := make([]int64, 0, len(raw))

	for _, s := range raw {
		n, err := parseRevocationID("RevocationIds", s)
		if err != nil {
			return nil, err
		}

		ids = append(ids, n)
	}

	return ids, nil
}

func (h *Handler) removeTrustStoreRevocations(w http.ResponseWriter, r *http.Request) {
	ts, ok := h.trustStoreManager(w, opRemoveTrustStoreRevocations)
	if !ok {
		return
	}

	ids, err := revocationIDs(r, true)
	if err != nil {
		writeErr(w, err)
		return
	}

	if err := ts.RemoveTrustStoreRevocations(r.Context(), r.Form.Get("TrustStoreArn"), ids); err != nil {
		writeErr(w, err)
		return
	}

	writeResult(w, opRemoveTrustStoreRevocations, nil)
}

func (h *Handler) describeTrustStoreRevocations(w http.ResponseWriter, r *http.Request) {
	ts, ok := h.trustStoreManager(w, opDescribeTrustStoreRevocation)
	if !ok {
		return
	}

	pageSize, ok := pageSizeOrErr(w, r)
	if !ok {
		return
	}

	ids, err := revocationIDs(r, false)
	if err != nil {
		writeErr(w, err)
		return
	}

	revs, err := ts.DescribeTrustStoreRevocations(r.Context(), r.Form.Get("TrustStoreArn"), ids)
	if err != nil {
		writeErr(w, err)
		return
	}

	start, end, next, err := pageWindow(r.Form.Get("Marker"), pageSize, len(revs))
	if err != nil {
		writeErr(w, err)
		return
	}

	writeResult(w, opDescribeTrustStoreRevocation, revocationsResultOf(revs[start:end], next))
}

func (h *Handler) getTrustStoreRevocationContent(w http.ResponseWriter, r *http.Request) {
	ts, ok := h.trustStoreManager(w, opGetTrustStoreRevocation)
	if !ok {
		return
	}

	id, err := parseRevocationID("RevocationId", r.Form.Get("RevocationId"))
	if err != nil {
		writeErr(w, err)
		return
	}

	obj, err := ts.GetTrustStoreRevocationContent(r.Context(), r.Form.Get("TrustStoreArn"), id)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeResult(w, opGetTrustStoreRevocation, locationResult{Location: objectLocation(r, obj)})
}

type associationsResult struct {
	TrustStoreAssociations struct {
		Member []struct {
			ResourceArn string `xml:"ResourceArn"`
		} `xml:"member"`
	} `xml:"TrustStoreAssociations"`
	NextMarker string `xml:"NextMarker,omitempty"`
}

func (h *Handler) describeTrustStoreAssociations(w http.ResponseWriter, r *http.Request) {
	ts, ok := h.trustStoreManager(w, opDescribeTrustStoreAssoc)
	if !ok {
		return
	}

	pageSize, ok := pageSizeOrErr(w, r)
	if !ok {
		return
	}

	arns, err := ts.DescribeTrustStoreAssociations(r.Context(), r.Form.Get("TrustStoreArn"))
	if err != nil {
		writeErr(w, err)
		return
	}

	start, end, next, err := pageWindow(r.Form.Get("Marker"), pageSize, len(arns))
	if err != nil {
		writeErr(w, err)
		return
	}

	var res associationsResult

	for _, a := range arns[start:end] {
		res.TrustStoreAssociations.Member = append(res.TrustStoreAssociations.Member, struct {
			ResourceArn string `xml:"ResourceArn"`
		}{a})
	}

	res.NextMarker = next

	writeResult(w, opDescribeTrustStoreAssoc, res)
}

func (h *Handler) deleteSharedTrustStoreAssociation(w http.ResponseWriter, r *http.Request) {
	ts, ok := h.trustStoreManager(w, opDeleteSharedTrustStoreAssoc)
	if !ok {
		return
	}

	if err := ts.DeleteSharedTrustStoreAssociation(r.Context(), r.Form.Get("TrustStoreArn"), r.Form.Get("ResourceArn")); err != nil {
		writeErr(w, err)
		return
	}

	writeResult(w, opDeleteSharedTrustStoreAssoc, nil)
}

type policyResult struct {
	Policy string `xml:"Policy"`
}

func (h *Handler) getResourcePolicy(w http.ResponseWriter, r *http.Request) {
	ts, ok := h.trustStoreManager(w, opGetResourcePolicy)
	if !ok {
		return
	}

	policy, err := ts.GetResourcePolicy(r.Context(), r.Form.Get("ResourceArn"))
	if err != nil {
		writeErr(w, err)
		return
	}

	writeResult(w, opGetResourcePolicy, policyResult{Policy: policy})
}

// pageSizeOrErr reads PageSize (1-400); it writes the error and reports false
// when out of range.
func pageSizeOrErr(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := r.Form.Get("PageSize")
	n := formInt(raw)

	if raw != "" && (n < 1 || n > maxLimitsPageSize) {
		writeErr(w, cerrors.Newf(cerrors.InvalidArgument, "PageSize must be between 1 and %d", maxLimitsPageSize))
		return 0, false
	}

	return n, true
}

// writeCoded writes an ELBv2 error with an explicit code (HTTP 400).
func writeCoded(w http.ResponseWriter, code, msg string) {
	awsquery.WriteQueryError(w, Namespace, http.StatusBadRequest, code, msg)
}

// duplicateTagKey returns a tag key that appears more than once, or "".
func duplicateTagKey(form url.Values, prefix string) string {
	seen := map[string]bool{}

	for _, i := range awsquery.CollectIndices(form, prefix) {
		k := form.Get(prefix + "." + strconv.Itoa(i) + ".Key")
		if seen[k] {
			return k
		}

		seen[k] = true
	}

	return ""
}
