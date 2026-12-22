package elasticache

import (
	"encoding/xml"
	"net/http"
	"net/url"
	"time"

	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
)

const (
	maxServerlessResults = 50
	storageUnitGB        = "GB"
)

type usageLimitXML struct {
	Maximum int    `xml:"Maximum,omitempty"`
	Minimum int    `xml:"Minimum,omitempty"`
	Unit    string `xml:"Unit,omitempty"`
}

type cacheUsageLimitsXML struct {
	DataStorage *usageLimitXML `xml:"DataStorage,omitempty"`
	ECPU        *usageLimitXML `xml:"ECPUPerSecond,omitempty"`
}

type serverlessCacheXML struct {
	Name                  string               `xml:"ServerlessCacheName"`
	Description           string               `xml:"Description,omitempty"`
	CreateTime            string               `xml:"CreateTime,omitempty"`
	Status                string               `xml:"Status"`
	Engine                string               `xml:"Engine"`
	MajorEngineVersion    string               `xml:"MajorEngineVersion,omitempty"`
	FullEngineVersion     string               `xml:"FullEngineVersion,omitempty"`
	ConnectionType        string               `xml:"ConnectionType,omitempty"`
	NetworkType           string               `xml:"NetworkType,omitempty"`
	StorageEncryptionType string               `xml:"StorageEncryptionType,omitempty"`
	KmsKeyID              string               `xml:"KmsKeyId,omitempty"`
	CacheUsageLimits      *cacheUsageLimitsXML `xml:"CacheUsageLimits,omitempty"`
	SecurityGroupIDs      []string             `xml:"SecurityGroupIds>SecurityGroupId,omitempty"`
	Endpoint              *endpointXML         `xml:"Endpoint,omitempty"`
	ReaderEndpoint        *endpointXML         `xml:"ReaderEndpoint,omitempty"`
	ARN                   string               `xml:"ARN,omitempty"`
	UserGroupID           string               `xml:"UserGroupId,omitempty"`
	SubnetIDs             []string             `xml:"SubnetIds>SubnetId,omitempty"`
	SnapshotRetentionLmt  int                  `xml:"SnapshotRetentionLimit"`
	DailySnapshotTime     string               `xml:"DailySnapshotTime,omitempty"`
}

type serverlessCacheResult struct {
	XMLName         xml.Name
	ServerlessCache serverlessCacheXML `xml:"ServerlessCache"`
}

type serverlessCacheListResult struct {
	XMLName          xml.Name
	NextToken        string               `xml:"NextToken,omitempty"`
	ServerlessCaches []serverlessCacheXML `xml:"ServerlessCaches>member"`
}

type serverlessConfigXML struct {
	Name               string `xml:"ServerlessCacheName,omitempty"`
	Engine             string `xml:"Engine,omitempty"`
	MajorEngineVersion string `xml:"MajorEngineVersion,omitempty"`
}

type serverlessSnapshotXML struct {
	Name             string              `xml:"ServerlessCacheSnapshotName"`
	ARN              string              `xml:"ARN,omitempty"`
	KmsKeyID         string              `xml:"KmsKeyId,omitempty"`
	SnapshotType     string              `xml:"SnapshotType,omitempty"`
	Status           string              `xml:"Status,omitempty"`
	CreateTime       string              `xml:"CreateTime,omitempty"`
	BytesUsedForCach string              `xml:"BytesUsedForCache,omitempty"`
	Configuration    serverlessConfigXML `xml:"ServerlessCacheConfiguration"`
}

type serverlessSnapshotResult struct {
	XMLName  xml.Name
	Snapshot serverlessSnapshotXML `xml:"ServerlessCacheSnapshot"`
}

type serverlessSnapshotListResult struct {
	XMLName   xml.Name
	NextToken string                  `xml:"NextToken,omitempty"`
	Snapshots []serverlessSnapshotXML `xml:"ServerlessCacheSnapshots>ServerlessCacheSnapshot"`
}

func limitXML(l *cachedriver.UsageLimit, unit string) *usageLimitXML {
	if l == nil {
		return nil
	}

	return &usageLimitXML{Maximum: l.Maximum, Minimum: l.Minimum, Unit: unit}
}

func toServerlessXML(sc *cachedriver.ServerlessCache) serverlessCacheXML {
	x := serverlessCacheXML{
		Name: sc.Name, Description: sc.Description, CreateTime: sc.CreatedAt.UTC().Format(time.RFC3339), Status: sc.Status,
		Engine: sc.Engine, MajorEngineVersion: sc.MajorEngineVersion, FullEngineVersion: sc.FullEngineVersion,
		ConnectionType: sc.ConnectionType, NetworkType: sc.NetworkType, StorageEncryptionType: sc.StorageEncryptionType,
		KmsKeyID: sc.KmsKeyID, SecurityGroupIDs: sc.SecurityGroupIDs, SubnetIDs: sc.SubnetIDs, ARN: sc.ARN,
		UserGroupID: sc.UserGroupID, SnapshotRetentionLmt: sc.SnapshotRetention, DailySnapshotTime: sc.DailySnapshotTime,
		Endpoint: &endpointXML{Address: sc.EndpointAddress, Port: sc.EndpointPort},
	}

	if sc.ReaderAddress != "" {
		x.ReaderEndpoint = &endpointXML{Address: sc.ReaderAddress, Port: sc.ReaderPort}
	}

	if l := sc.UsageLimits; l != nil {
		x.CacheUsageLimits = &cacheUsageLimitsXML{DataStorage: limitXML(l.DataStorage, storageUnitGB), ECPU: limitXML(l.ECPU, "")}
	}

	return x
}

func toServerlessSnapshotXML(s *cachedriver.ServerlessCacheSnapshot) serverlessSnapshotXML {
	return serverlessSnapshotXML{
		Name: s.Name, ARN: s.ARN, KmsKeyID: s.KmsKeyID, SnapshotType: s.SnapshotType, Status: s.Status,
		CreateTime: s.CreatedAt.UTC().Format(time.RFC3339), BytesUsedForCach: s.BytesUsed,
		Configuration: serverlessConfigXML{Name: s.CacheName, Engine: s.Engine, MajorEngineVersion: s.MajorVersion},
	}
}

// parseUsageLimits reads CacheUsageLimits.{DataStorage,ECPUPerSecond}. It
// returns nil when the request carries none.
func parseUsageLimits(form url.Values) (*cachedriver.CacheUsageLimits, error) {
	storage, err := parseDataStorage(form)
	if err != nil {
		return nil, err
	}

	var ecpu *cachedriver.UsageLimit

	if form.Has("CacheUsageLimits.ECPUPerSecond.Maximum") || form.Has("CacheUsageLimits.ECPUPerSecond.Minimum") {
		if ecpu, err = parseLimit(form, "CacheUsageLimits.ECPUPerSecond"); err != nil {
			return nil, err
		}
	}

	if storage == nil && ecpu == nil {
		return nil, nil
	}

	return &cachedriver.CacheUsageLimits{DataStorage: storage, ECPU: ecpu}, nil
}

func parseDataStorage(form url.Values) (*cachedriver.UsageLimit, error) {
	const prefix = "CacheUsageLimits.DataStorage"

	if !form.Has(prefix+".Maximum") && !form.Has(prefix+".Minimum") && !form.Has(prefix+".Unit") {
		return nil, nil
	}

	if form.Get(prefix+".Unit") != storageUnitGB {
		return nil, paramValueError("%s.Unit must be %s", prefix, storageUnitGB)
	}

	return parseLimit(form, prefix)
}

func parseLimit(form url.Values, prefix string) (*cachedriver.UsageLimit, error) {
	var l cachedriver.UsageLimit

	maxV, err := parseOptionalInt(form, prefix+".Maximum")
	if err != nil {
		return nil, err
	}

	minV, err := parseOptionalInt(form, prefix+".Minimum")
	if err != nil {
		return nil, err
	}

	l.Maximum, l.Minimum = intOrZero(maxV), intOrZero(minV)

	return &l, nil
}

func (h *Handler) serverlessCaches(w http.ResponseWriter) (cachedriver.ServerlessCaches, bool) {
	sc, ok := h.cache.(cachedriver.ServerlessCaches)
	if !ok {
		writeUnsupported(w, "serverless caches")
	}

	return sc, ok
}

func writeServerless(w http.ResponseWriter, action string, sc *cachedriver.ServerlessCache) {
	writeResult(w, action, &serverlessCacheResult{XMLName: resultName(action), ServerlessCache: toServerlessXML(sc)})
}

func writeServerlessSnapshot(w http.ResponseWriter, action string, s *cachedriver.ServerlessCacheSnapshot) {
	writeResult(w, action, &serverlessSnapshotResult{XMLName: resultName(action), Snapshot: toServerlessSnapshotXML(s)})
}

func (h *Handler) createServerlessCache(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.serverlessCaches(w)
	if !ok {
		return
	}

	form := r.Form

	limits, err := parseUsageLimits(form)
	if err != nil {
		writeErr(w, err)
		return
	}

	retention, err := parseOptionalInt(form, "SnapshotRetentionLimit")
	if err != nil {
		writeErr(w, err)
		return
	}

	sc, err := svc.CreateServerlessCache(r.Context(), &cachedriver.ServerlessCacheConfig{
		Name: form.Get("ServerlessCacheName"), Description: form.Get("Description"), Engine: form.Get("Engine"),
		MajorEngineVersion: form.Get("MajorEngineVersion"), ConnectionType: form.Get("ConnectionType"),
		NetworkType: form.Get("NetworkType"), KmsKeyID: form.Get("KmsKeyId"), UsageLimits: limits,
		SubnetIDs:         awsquery.ListStrings(form, "SubnetIds.SubnetId"),
		SecurityGroupIDs:  awsquery.ListStrings(form, "SecurityGroupIds.SecurityGroupId"),
		SnapshotRetention: retention, DailySnapshotTime: form.Get("DailySnapshotTime"),
		UserGroupID: form.Get("UserGroupId"), Tags: parseTags(form),
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	writeServerless(w, "CreateServerlessCache", sc)
}

func (h *Handler) modifyServerlessCache(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.serverlessCaches(w)
	if !ok {
		return
	}

	form := r.Form

	limits, err := parseUsageLimits(form)
	if err != nil {
		writeErr(w, err)
		return
	}

	retention, err := parseOptionalInt(form, "SnapshotRetentionLimit")
	if err != nil {
		writeErr(w, err)
		return
	}

	remove := optionalBool(form, "RemoveUserGroup")

	sc, err := svc.ModifyServerlessCache(r.Context(), &cachedriver.ServerlessCacheChange{
		Name: form.Get("ServerlessCacheName"), Description: optionalString(form, "Description"), Engine: form.Get("Engine"),
		MajorEngineVersion: form.Get("MajorEngineVersion"), UsageLimits: limits,
		SecurityGroupIDs:  awsquery.ListStrings(form, "SecurityGroupIds.SecurityGroupId"),
		SnapshotRetention: retention, DailySnapshotTime: optionalString(form, "DailySnapshotTime"),
		UserGroupID: form.Get("UserGroupId"), RemoveUserGroup: remove != nil && *remove,
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	writeServerless(w, "ModifyServerlessCache", sc)
}

func (h *Handler) deleteServerlessCache(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.serverlessCaches(w)
	if !ok {
		return
	}

	sc, err := svc.DeleteServerlessCache(r.Context(), r.Form.Get("ServerlessCacheName"), r.Form.Get("FinalSnapshotName"))
	if err != nil {
		writeErr(w, err)
		return
	}

	writeServerless(w, "DeleteServerlessCache", sc)
}

func (h *Handler) describeServerlessCaches(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.serverlessCaches(w)
	if !ok {
		return
	}

	all, err := svc.DescribeServerlessCaches(r.Context(), r.Form.Get("ServerlessCacheName"))
	if err != nil {
		writeErr(w, err)
		return
	}

	page, next, err := pageWith(r.Form, "MaxResults", "NextToken", 1, maxServerlessResults, all)
	if err != nil {
		writeErr(w, err)
		return
	}

	out := serverlessCacheListResult{
		XMLName: resultName("DescribeServerlessCaches"), NextToken: next, ServerlessCaches: make([]serverlessCacheXML, 0, len(page)),
	}
	for i := range page {
		out.ServerlessCaches = append(out.ServerlessCaches, toServerlessXML(&page[i]))
	}

	writeResult(w, "DescribeServerlessCaches", &out)
}

func (h *Handler) createServerlessCacheSnapshot(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.serverlessCaches(w)
	if !ok {
		return
	}

	s, err := svc.CreateServerlessCacheSnapshot(r.Context(), r.Form.Get("ServerlessCacheSnapshotName"),
		r.Form.Get("ServerlessCacheName"), r.Form.Get("KmsKeyId"), parseTags(r.Form))
	if err != nil {
		writeErr(w, err)
		return
	}

	writeServerlessSnapshot(w, "CreateServerlessCacheSnapshot", s)
}

func (h *Handler) describeServerlessCacheSnapshots(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.serverlessCaches(w)
	if !ok {
		return
	}

	all, err := svc.DescribeServerlessCacheSnapshots(r.Context(), r.Form.Get("ServerlessCacheSnapshotName"),
		r.Form.Get("ServerlessCacheName"), r.Form.Get("SnapshotType"))
	if err != nil {
		writeErr(w, err)
		return
	}

	page, next, err := pageWith(r.Form, "MaxResults", "NextToken", 1, maxServerlessResults, all)
	if err != nil {
		writeErr(w, err)
		return
	}

	out := serverlessSnapshotListResult{
		XMLName: resultName("DescribeServerlessCacheSnapshots"), NextToken: next,
		Snapshots: make([]serverlessSnapshotXML, 0, len(page)),
	}
	for i := range page {
		out.Snapshots = append(out.Snapshots, toServerlessSnapshotXML(&page[i]))
	}

	writeResult(w, "DescribeServerlessCacheSnapshots", &out)
}

func (h *Handler) deleteServerlessCacheSnapshot(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.serverlessCaches(w)
	if !ok {
		return
	}

	s, err := svc.DeleteServerlessCacheSnapshot(r.Context(), r.Form.Get("ServerlessCacheSnapshotName"))
	if err != nil {
		writeErr(w, err)
		return
	}

	writeServerlessSnapshot(w, "DeleteServerlessCacheSnapshot", s)
}

func (h *Handler) copyServerlessCacheSnapshot(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.serverlessCaches(w)
	if !ok {
		return
	}

	s, err := svc.CopyServerlessCacheSnapshot(r.Context(), r.Form.Get("SourceServerlessCacheSnapshotName"),
		r.Form.Get("TargetServerlessCacheSnapshotName"), r.Form.Get("KmsKeyId"), parseTags(r.Form))
	if err != nil {
		writeErr(w, err)
		return
	}

	writeServerlessSnapshot(w, "CopyServerlessCacheSnapshot", s)
}

func (h *Handler) exportServerlessCacheSnapshot(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.serverlessCaches(w)
	if !ok {
		return
	}

	s, err := svc.ExportServerlessCacheSnapshot(r.Context(), r.Form.Get("ServerlessCacheSnapshotName"), r.Form.Get("S3BucketName"))
	if err != nil {
		writeErr(w, err)
		return
	}

	writeServerlessSnapshot(w, "ExportServerlessCacheSnapshot", s)
}
