package s3

import (
	"encoding/xml"
	"io"
	"maps"
	"net/http"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// metricsPageSize is the page size of ListBucketMetricsConfigurations.
const metricsPageSize = 100

// minAndPredicates is the fewest parts an And filter may have.
const minAndPredicates = 2

// metricsConfigXML is the MetricsConfiguration document.
type metricsConfigXML struct {
	XMLName xml.Name          `xml:"MetricsConfiguration"`
	Xmlns   string            `xml:"xmlns,attr,omitempty"`
	ID      string            `xml:"Id"`
	Filter  *metricsFilterXML `xml:"Filter"`
}

// metricsFilterXML holds one of its parts, or several in And.
type metricsFilterXML struct {
	Prefix         *string        `xml:"Prefix"`
	Tag            *tagXML        `xml:"Tag"`
	AccessPointARN *string        `xml:"AccessPointArn"`
	And            *metricsAndXML `xml:"And"`
}

type metricsAndXML struct {
	Prefix         *string  `xml:"Prefix"`
	Tags           []tagXML `xml:"Tag"`
	AccessPointARN *string  `xml:"AccessPointArn"`
}

type listMetricsConfigsXML struct {
	XMLName               xml.Name           `xml:"ListMetricsConfigurationsResult"`
	Xmlns                 string             `xml:"xmlns,attr"`
	IsTruncated           bool               `xml:"IsTruncated"`
	ContinuationToken     string             `xml:"ContinuationToken,omitempty"`
	NextContinuationToken string             `xml:"NextContinuationToken,omitempty"`
	Configurations        []metricsConfigXML `xml:"MetricsConfiguration"`
}

// metricsOp runs a ?metrics operation on a driver that has metrics
// configurations, and answers 501 otherwise.
func metricsOp(f func(*Handler, http.ResponseWriter, *http.Request, string, driver.MetricsBucket)) opHandler {
	return func(h *Handler, w http.ResponseWriter, r *http.Request, a *opArgs) {
		mb, ok := h.bucket.(driver.MetricsBucket)
		if !ok {
			writeErr(w, cerrors.New(cerrors.Unimplemented, msgNotImplemented))
			return
		}

		f(h, w, r, a.bucket, mb)
	}
}

// putMetricsConfiguration answers PUT /{bucket}?metrics&id=.
func (*Handler) putMetricsConfiguration(w http.ResponseWriter, r *http.Request, bucket string, mb driver.MetricsBucket) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxConfigBody))
	if err != nil {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "MalformedXML", msgMalformedXML))
		return
	}

	cfg, ok := parseMetricsConfig(body)
	if !ok {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "MalformedXML", msgMalformedXML))
		return
	}

	if err := mb.PutBucketMetricsConfiguration(r.Context(), bucket, r.URL.Query().Get("id"), cfg); err != nil {
		writeErr(w, err)
		return
	}

	w.WriteHeader(http.StatusOK)
}

// getMetricsConfiguration answers GET /{bucket}?metrics&id=.
func (*Handler) getMetricsConfiguration(w http.ResponseWriter, r *http.Request, bucket string, mb driver.MetricsBucket) {
	cfg, err := mb.GetBucketMetricsConfiguration(r.Context(), bucket, r.URL.Query().Get("id"))
	if err != nil {
		writeErr(w, err)
		return
	}

	doc := metricsConfigToXML(cfg)
	doc.Xmlns = xmlns

	wire.WriteXML(w, http.StatusOK, doc)
}

// deleteMetricsConfiguration answers DELETE /{bucket}?metrics&id=.
func (*Handler) deleteMetricsConfiguration(w http.ResponseWriter, r *http.Request, bucket string, mb driver.MetricsBucket) {
	if err := mb.DeleteBucketMetricsConfiguration(r.Context(), bucket, r.URL.Query().Get("id")); err != nil {
		writeErr(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// listMetricsConfigurations answers GET /{bucket}?metrics.
func (*Handler) listMetricsConfigurations(w http.ResponseWriter, r *http.Request, bucket string, mb driver.MetricsBucket) {
	configs, err := mb.ListBucketMetricsConfigurations(r.Context(), bucket)
	if err != nil {
		writeErr(w, err)
		return
	}

	token := r.URL.Query().Get("continuation-token")

	page, err := pagination.KeyedPage(configs,
		func(c driver.MetricsConfiguration) []string { return []string{c.ID} }, pagination.Ascending, token, metricsPageSize)
	if err != nil {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, "The continuation token provided is incorrect"))
		return
	}

	res := listMetricsConfigsXML{
		Xmlns: xmlns, IsTruncated: page.NextPageToken != "", ContinuationToken: token, NextContinuationToken: page.NextPageToken,
	}
	for i := range page.Items {
		res.Configurations = append(res.Configurations, metricsConfigToXML(&page.Items[i]))
	}

	wire.WriteXML(w, http.StatusOK, res)
}

// parseMetricsConfig reads a MetricsConfiguration document. ok is false when
// it does not follow the schema of S3: a Filter has exactly one part, and an
// And at least two.
func parseMetricsConfig(body []byte) (driver.MetricsConfiguration, bool) {
	var doc metricsConfigXML
	if err := xml.Unmarshal(body, &doc); err != nil {
		return driver.MetricsConfiguration{}, false
	}

	cfg := driver.MetricsConfiguration{ID: doc.ID}
	if doc.Filter == nil {
		return cfg, true
	}

	f, tags := doc.Filter, []tagXML(nil)
	if f.Tag != nil {
		tags = []tagXML{*f.Tag}
	}

	parts := countSet(f.Prefix != nil, f.AccessPointARN != nil, f.Tag != nil, f.And != nil)
	prefix, accessPoint := f.Prefix, f.AccessPointARN

	if f.And != nil {
		if countSet(f.And.Prefix != nil, f.And.AccessPointARN != nil)+len(f.And.Tags) < minAndPredicates {
			return driver.MetricsConfiguration{}, false
		}

		prefix, accessPoint, tags = f.And.Prefix, f.And.AccessPointARN, f.And.Tags
	}

	tagSet, err := tagSetMap(tags)
	if err != nil || parts != 1 {
		return driver.MetricsConfiguration{}, false
	}

	cfg.Filter = &driver.MetricsFilter{Prefix: prefix, Tags: tagSet}
	if accessPoint != nil {
		cfg.Filter.AccessPointARN = *accessPoint
	}

	return cfg, true
}

func countSet(set ...bool) int {
	n := 0

	for _, s := range set {
		if s {
			n++
		}
	}

	return n
}

func metricsConfigToXML(cfg *driver.MetricsConfiguration) metricsConfigXML {
	doc := metricsConfigXML{ID: cfg.ID}
	if cfg.Filter == nil {
		return doc
	}

	parts := metricsAndXML{Prefix: cfg.Filter.Prefix}
	for _, k := range slices.Sorted(maps.Keys(cfg.Filter.Tags)) {
		parts.Tags = append(parts.Tags, tagXML{Key: k, Value: cfg.Filter.Tags[k]})
	}

	if cfg.Filter.AccessPointARN != "" {
		parts.AccessPointARN = &cfg.Filter.AccessPointARN
	}

	if countSet(parts.Prefix != nil, parts.AccessPointARN != nil)+len(parts.Tags) >= minAndPredicates {
		doc.Filter = &metricsFilterXML{And: &parts}
		return doc
	}

	doc.Filter = &metricsFilterXML{Prefix: parts.Prefix, AccessPointARN: parts.AccessPointARN}
	if len(parts.Tags) == 1 {
		doc.Filter.Tag = &parts.Tags[0]
	}

	return doc
}
