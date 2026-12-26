package route53

import (
	"encoding/xml"
	"net"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	dnsdriver "github.com/stackshy/cloudemu/v2/services/dns/driver"
)

// healthCheckPrefix roots the Route 53 health-check REST URLs:
//
//	POST   /2013-04-01/healthcheck          CreateHealthCheck
//	GET    /2013-04-01/healthcheck          ListHealthChecks
//	GET    /2013-04-01/healthcheck/{id}     GetHealthCheck
//	POST   /2013-04-01/healthcheck/{id}     UpdateHealthCheck
//	DELETE /2013-04-01/healthcheck/{id}     DeleteHealthCheck
const healthCheckPrefix = "/2013-04-01/healthcheck"

// healthCheckVersion is the version stamped on every health check; the mock
// does not track config revisions.
const healthCheckVersion = 1

type healthCheckConfigXML struct {
	IPAddress                string `xml:"IPAddress,omitempty"`
	Port                     int    `xml:"Port,omitempty"`
	Type                     string `xml:"Type,omitempty"`
	ResourcePath             string `xml:"ResourcePath,omitempty"`
	FullyQualifiedDomainName string `xml:"FullyQualifiedDomainName,omitempty"`
	RequestInterval          int    `xml:"RequestInterval,omitempty"`
	FailureThreshold         int    `xml:"FailureThreshold,omitempty"`
	SearchString             string `xml:"SearchString,omitempty"`
	Inverted                 *bool  `xml:"Inverted,omitempty"`
	HealthThreshold          *int   `xml:"HealthThreshold,omitempty"`
	// ChildHealthChecks is a pointer so an empty list still writes the element.
	ChildHealthChecks            *childHealthChecksXML `xml:"ChildHealthChecks,omitempty"`
	AlarmIdentifier              *alarmIdentifierXML   `xml:"AlarmIdentifier,omitempty"`
	InsufficientDataHealthStatus string                `xml:"InsufficientDataHealthStatus,omitempty"`
	MeasureLatency               *bool                 `xml:"MeasureLatency,omitempty"`
	EnableSNI                    *bool                 `xml:"EnableSNI,omitempty"`
	Disabled                     *bool                 `xml:"Disabled,omitempty"`
	Regions                      *healthRegionsXML     `xml:"Regions,omitempty"`
}

type healthRegionsXML struct {
	Names []string `xml:"Region"`
}

type childHealthChecksXML struct {
	IDs []string `xml:"ChildHealthCheck"`
}

type alarmIdentifierXML struct {
	Region string `xml:"Region"`
	Name   string `xml:"Name"`
}

type healthCheckXML struct {
	ID                 string               `xml:"Id"`
	CallerReference    string               `xml:"CallerReference"`
	HealthCheckConfig  healthCheckConfigXML `xml:"HealthCheckConfig"`
	HealthCheckVersion int                  `xml:"HealthCheckVersion"`
}

type createHealthCheckRequest struct {
	XMLName           xml.Name             `xml:"CreateHealthCheckRequest"`
	CallerReference   string               `xml:"CallerReference"`
	HealthCheckConfig healthCheckConfigXML `xml:"HealthCheckConfig"`
}

type createHealthCheckResponse struct {
	XMLName     xml.Name       `xml:"CreateHealthCheckResponse"`
	Xmlns       string         `xml:"xmlns,attr"`
	HealthCheck healthCheckXML `xml:"HealthCheck"`
}

type getHealthCheckResponse struct {
	XMLName     xml.Name       `xml:"GetHealthCheckResponse"`
	Xmlns       string         `xml:"xmlns,attr"`
	HealthCheck healthCheckXML `xml:"HealthCheck"`
}

type listHealthChecksResponse struct {
	XMLName      xml.Name         `xml:"ListHealthChecksResponse"`
	Xmlns        string           `xml:"xmlns,attr"`
	HealthChecks []healthCheckXML `xml:"HealthChecks>HealthCheck"`
	// Marker echoes the request marker; NextMarker is present only on a truncated
	// page and carries the health-check id the caller passes back as Marker.
	Marker      string `xml:"Marker,omitempty"`
	IsTruncated bool   `xml:"IsTruncated"`
	NextMarker  string `xml:"NextMarker,omitempty"`
	MaxItems    int    `xml:"MaxItems"`
}

type updateHealthCheckRequest struct {
	XMLName                  xml.Name `xml:"UpdateHealthCheckRequest"`
	IPAddress                string   `xml:"IPAddress"`
	Port                     int      `xml:"Port"`
	ResourcePath             string   `xml:"ResourcePath"`
	FullyQualifiedDomainName string   `xml:"FullyQualifiedDomainName"`
	FailureThreshold         int      `xml:"FailureThreshold"`

	SearchString                 string                `xml:"SearchString"`
	Inverted                     *bool                 `xml:"Inverted"`
	HealthThreshold              *int                  `xml:"HealthThreshold"`
	ChildHealthChecks            *childHealthChecksXML `xml:"ChildHealthChecks"`
	AlarmIdentifier              *alarmIdentifierXML   `xml:"AlarmIdentifier"`
	InsufficientDataHealthStatus string                `xml:"InsufficientDataHealthStatus"`
	EnableSNI                    *bool                 `xml:"EnableSNI"`
	Disabled                     *bool                 `xml:"Disabled"`
	Regions                      *healthRegionsXML     `xml:"Regions"`
}

type updateHealthCheckResponse struct {
	XMLName     xml.Name       `xml:"UpdateHealthCheckResponse"`
	Xmlns       string         `xml:"xmlns,attr"`
	HealthCheck healthCheckXML `xml:"HealthCheck"`
}

type deleteHealthCheckResponse struct {
	XMLName xml.Name `xml:"DeleteHealthCheckResponse"`
	Xmlns   string   `xml:"xmlns,attr"`
}

func (h *Handler) createHealthCheck(w http.ResponseWriter, r *http.Request) {
	var req createHealthCheckRequest
	if !decodeXML(w, r, &req) {
		return
	}

	cfg := toHealthCheckConfig(&req.HealthCheckConfig)
	cfg.CallerReference = req.CallerReference

	info, err := h.dns.CreateHealthCheck(r.Context(), cfg)
	if err != nil {
		writeHealthCheckErr(w, err)
		return
	}

	w.Header().Set("Location", healthCheckPrefix+"/"+info.ID)
	wire.WriteXML(w, http.StatusCreated, createHealthCheckResponse{Xmlns: xmlns, HealthCheck: toHealthCheckXML(info)})
}

func (h *Handler) getHealthCheck(w http.ResponseWriter, r *http.Request, id string) {
	info, err := h.dns.GetHealthCheck(r.Context(), id)
	if err != nil {
		writeHealthCheckErr(w, err)
		return
	}

	wire.WriteXML(w, http.StatusOK, getHealthCheckResponse{Xmlns: xmlns, HealthCheck: toHealthCheckXML(info)})
}

// listHealthChecks answers ListHealthChecks. Health checks are returned in a
// stable id order and paginated Route 53 Marker-style: maxitems bounds the page
// and NextMarker (echoed back as the next marker) resumes at the following id.
func (h *Handler) listHealthChecks(w http.ResponseWriter, r *http.Request) {
	infos, err := h.dns.ListHealthChecks(r.Context())
	if err != nil {
		writeHealthCheckErr(w, err)
		return
	}

	checks := make([]healthCheckXML, 0, len(infos))
	for i := range infos {
		checks = append(checks, toHealthCheckXML(&infos[i]))
	}

	marker := r.URL.Query().Get("marker")
	maxItems := parseMaxItems(r.URL.Query().Get("maxitems"))
	page, next := markerPage(checks, marker, maxItems, func(c healthCheckXML) string { return c.ID })

	wire.WriteXML(w, http.StatusOK, listHealthChecksResponse{
		Xmlns:        xmlns,
		HealthChecks: page,
		Marker:       marker,
		IsTruncated:  next != "",
		NextMarker:   next,
		MaxItems:     maxItems,
	})
}

// updateHealthCheck merges the request's mutable fields onto the existing check.
// Real Route 53's UpdateHealthCheck omits the immutable Type and
// RequestInterval, so those are preserved.
func (h *Handler) updateHealthCheck(w http.ResponseWriter, r *http.Request, id string) {
	var req updateHealthCheckRequest
	if !decodeXML(w, r, &req) {
		return
	}

	existing, err := h.dns.GetHealthCheck(r.Context(), id)
	if err != nil {
		writeHealthCheckErr(w, err)
		return
	}

	cfg := dnsdriver.HealthCheckConfig{
		Endpoint:         firstNonEmpty(req.IPAddress, req.FullyQualifiedDomainName, existing.Endpoint),
		Port:             valueOr(req.Port, existing.Port),
		Protocol:         existing.Protocol,
		Path:             firstNonEmpty(req.ResourcePath, existing.Path),
		IntervalSeconds:  existing.IntervalSeconds,
		FailureThreshold: valueOr(req.FailureThreshold, existing.FailureThreshold),

		SearchString:                 req.SearchString,
		Inverted:                     req.Inverted,
		HealthThreshold:              req.HealthThreshold,
		ChildHealthChecks:            req.ChildHealthChecks.ids(),
		AlarmIdentifier:              req.AlarmIdentifier.toDriver(),
		InsufficientDataHealthStatus: req.InsufficientDataHealthStatus,
		EnableSNI:                    req.EnableSNI,
		Disabled:                     req.Disabled,
		Regions:                      req.Regions.names(),
	}

	info, err := h.dns.UpdateHealthCheck(r.Context(), id, cfg)
	if err != nil {
		writeHealthCheckErr(w, err)
		return
	}

	wire.WriteXML(w, http.StatusOK, updateHealthCheckResponse{Xmlns: xmlns, HealthCheck: toHealthCheckXML(info)})
}

func (h *Handler) deleteHealthCheck(w http.ResponseWriter, r *http.Request, id string) {
	if err := h.dns.DeleteHealthCheck(r.Context(), id); err != nil {
		writeHealthCheckErr(w, err)
		return
	}

	wire.WriteXML(w, http.StatusOK, deleteHealthCheckResponse{Xmlns: xmlns})
}

// toHealthCheckConfig maps a parsed config element to the driver config. Route
// 53 carries the target as either IPAddress or FullyQualifiedDomainName; the
// driver keeps a single Endpoint.
func toHealthCheckConfig(x *healthCheckConfigXML) dnsdriver.HealthCheckConfig {
	return dnsdriver.HealthCheckConfig{
		Endpoint:         firstNonEmpty(x.IPAddress, x.FullyQualifiedDomainName),
		Port:             x.Port,
		Protocol:         x.Type,
		Path:             x.ResourcePath,
		IntervalSeconds:  x.RequestInterval,
		FailureThreshold: x.FailureThreshold,

		SearchString:                 x.SearchString,
		Inverted:                     x.Inverted,
		HealthThreshold:              x.HealthThreshold,
		ChildHealthChecks:            x.ChildHealthChecks.ids(),
		AlarmIdentifier:              x.AlarmIdentifier.toDriver(),
		InsufficientDataHealthStatus: x.InsufficientDataHealthStatus,
		MeasureLatency:               x.MeasureLatency,
		EnableSNI:                    x.EnableSNI,
		Disabled:                     x.Disabled,
		Regions:                      x.Regions.names(),
	}
}

// names returns the probe regions, nil (unchanged on update) when the element
// is missing.
func (r *healthRegionsXML) names() []string {
	if r == nil {
		return nil
	}

	return append([]string{}, r.Names...)
}

// ids returns the child check IDs. A missing element gives nil, which means
// "unchanged" on update. A present but empty element gives an empty list.
func (c *childHealthChecksXML) ids() []string {
	if c == nil {
		return nil
	}

	return append([]string{}, c.IDs...)
}

func (a *alarmIdentifierXML) toDriver() *dnsdriver.HealthCheckAlarm {
	if a == nil {
		return nil
	}

	return &dnsdriver.HealthCheckAlarm{Region: a.Region, Name: a.Name}
}

// setRoute53Fields writes the Route 53 only fields into a response config.
// Each type returns only the fields that apply to it, as real Route 53 does.
func setRoute53Fields(cfg *healthCheckConfigXML, info *dnsdriver.HealthCheckInfo) {
	inverted, disabled := info.Inverted, info.Disabled
	cfg.Inverted, cfg.Disabled = &inverted, &disabled
	cfg.SearchString = info.SearchString

	switch info.Protocol {
	case "CALCULATED":
		threshold := info.HealthThreshold
		cfg.HealthThreshold = &threshold
		cfg.ChildHealthChecks = &childHealthChecksXML{IDs: info.ChildHealthChecks}
	case "CLOUDWATCH_METRIC":
		if info.AlarmIdentifier != nil {
			cfg.AlarmIdentifier = &alarmIdentifierXML{Region: info.AlarmIdentifier.Region, Name: info.AlarmIdentifier.Name}
		}

		cfg.InsufficientDataHealthStatus = info.InsufficientDataHealthStatus
	case "RECOVERY_CONTROL":
	default:
		latency, sni := info.MeasureLatency, info.EnableSNI
		cfg.MeasureLatency, cfg.EnableSNI = &latency, &sni

		if len(info.Regions) > 0 {
			cfg.Regions = &healthRegionsXML{Names: info.Regions}
		}
	}
}

func toHealthCheckXML(info *dnsdriver.HealthCheckInfo) healthCheckXML {
	cfg := healthCheckConfigXML{
		Port:             info.Port,
		Type:             info.Protocol,
		ResourcePath:     info.Path,
		RequestInterval:  info.IntervalSeconds,
		FailureThreshold: info.FailureThreshold,
	}

	if net.ParseIP(info.Endpoint) != nil {
		cfg.IPAddress = info.Endpoint
	} else {
		cfg.FullyQualifiedDomainName = info.Endpoint
	}

	setRoute53Fields(&cfg, info)

	return healthCheckXML{
		ID: info.ID, CallerReference: info.CallerReference, HealthCheckConfig: cfg, HealthCheckVersion: healthCheckVersion,
	}
}

func writeHealthCheckErr(w http.ResponseWriter, err error) {
	switch {
	case cerrors.IsNotFound(err):
		writeError(w, http.StatusNotFound, "NoSuchHealthCheck", cleanMsg(err))
	case cerrors.IsInvalidArgument(err):
		writeError(w, http.StatusBadRequest, "InvalidInput", cleanMsg(err))
	default:
		writeError(w, http.StatusInternalServerError, "InternalError", cleanMsg(err))
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}

	return ""
}

func valueOr(v, fallback int) int {
	if v != 0 {
		return v
	}

	return fallback
}
