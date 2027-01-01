package aps

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

// serveScrapers routes the /scrapers tree.
func (h *Handler) serveScrapers(w http.ResponseWriter, r *http.Request, rest []string) {
	switch len(rest) {
	case depthCollection:
		h.serveScraperCollection(w, r)
	case depthItem:
		h.serveScraperItem(w, r, rest[0])
	case depthSub:
		h.serveScraperLogging(w, r, rest[0])
	default:
		notFoundPath(w, r.URL.Path)
	}
}

func (h *Handler) serveScraperCollection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		h.createScraper(w, r)
	case http.MethodGet:
		h.listScrapers(w, r)
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) serveScraperItem(w http.ResponseWriter, r *http.Request, id string) {
	switch r.Method {
	case http.MethodGet:
		h.describeScraper(w, r, id)
	case http.MethodPut:
		h.updateScraper(w, r, id)
	case http.MethodDelete:
		h.deleteScraper(w, r, id)
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) createScraper(w http.ResponseWriter, r *http.Request) {
	var req scraperRequest

	ctx, ok := decodeBody(w, r, &req)
	if !ok {
		return
	}

	in := &driver.CreateScraperInput{
		Alias:             stringOrEmpty(req.Alias),
		AliasSet:          req.Alias != nil,
		ConfigurationBlob: req.ScrapeConfiguration.ConfigurationBlob,
		Source:            driver.ScraperSource{EKS: (*driver.EKSSource)(req.Source.EKS), VPC: (*driver.VPCSource)(req.Source.VPC)},
		Exporters:         mapSlice(req.Exporters, exporterToDriver),
		RoleConfiguration: (*driver.ScraperRoleConfiguration)(req.RoleConfiguration),
		ClientToken:       req.ClientToken,
		Tags:              req.Tags,
	}

	if d := destinationToDriver(req.Destination); d != nil {
		in.Destination = *d
	}

	s, err := h.aps.CreateScraper(ctx, in)
	writeScraper(w, s, err)
}

func (h *Handler) updateScraper(w http.ResponseWriter, r *http.Request, id string) {
	var req scraperRequest

	ctx, ok := decodeBody(w, r, &req)
	if !ok {
		return
	}

	s, err := h.aps.UpdateScraper(ctx, &driver.UpdateScraperInput{
		ScraperID:         id,
		Alias:             stringOrEmpty(req.Alias),
		AliasSet:          req.Alias != nil,
		ConfigurationBlob: req.ScrapeConfiguration.ConfigurationBlob,
		Destination:       destinationToDriver(req.Destination),
		Exporters:         mapSlice(req.Exporters, exporterToDriver),
		RoleConfiguration: (*driver.ScraperRoleConfiguration)(req.RoleConfiguration),
	})
	writeScraper(w, s, err)
}

// writeScraper answers a create or update.
func writeScraper(w http.ResponseWriter, s *driver.Scraper, err error) {
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusAccepted, scraperResultJSON{
		ScraperID: s.ScraperID, Arn: s.Arn, Status: statusJSON{StatusCode: s.Status}, Tags: s.Tags,
	})
}

func (h *Handler) describeScraper(w http.ResponseWriter, r *http.Request, id string) {
	s, err := h.aps.DescribeScraper(r.Context(), id)
	if err != nil {
		writeErr(w, err)

		return
	}

	out := scraperToWire(s)
	out.ScrapeConfiguration = &scrapeConfigurationJSON{ConfigurationBlob: s.ConfigurationBlob}

	writeJSON(w, http.StatusOK, map[string]scraperJSON{"scraper": out})
}

func (h *Handler) deleteScraper(w http.ResponseWriter, r *http.Request, id string) {
	s, err := h.aps.DeleteScraper(r.Context(), id)
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusAccepted, scraperResultJSON{ScraperID: s.ScraperID, Status: statusJSON{StatusCode: s.Status}})
}

func (h *Handler) listScrapers(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	page, ok := decodePage(w, q)
	if !ok {
		return
	}

	// Every query parameter that is not for paging is a filter.
	q.Del(queryNextToken)
	q.Del(queryMaxResults)

	scrapers, next, err := h.aps.ListScrapers(r.Context(), q, page)
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusOK, scraperListJSON{Scrapers: mapSlice(scrapers, scraperToWire), NextToken: next})
}

// scraperToWire renders a scraper as its ListScrapers summary.
func scraperToWire(s *driver.Scraper) scraperJSON {
	return scraperJSON{
		Alias:             s.Alias,
		ScraperID:         s.ScraperID,
		Arn:               s.Arn,
		RoleArn:           s.RoleArn,
		Status:            statusJSON{StatusCode: s.Status},
		CreatedAt:         epochOrNil(s.CreatedAt),
		LastModifiedAt:    epochOrNil(s.LastModifiedAt),
		Tags:              s.Tags,
		Source:            sourceJSON{EKS: (*eksSourceJSON)(s.Source.EKS), VPC: (*vpcSourceJSON)(s.Source.VPC)},
		Destination:       destinationToWire(s.Destination),
		Exporters:         mapSlice(s.Exporters, exporterToWire),
		RoleConfiguration: (*roleConfigurationJSON)(s.RoleConfiguration),
	}
}

func stringOrEmpty(s *string) string {
	if s == nil {
		return ""
	}

	return *s
}

func destinationToDriver(d *destinationJSON) *driver.ScraperDestination {
	if d == nil {
		return nil
	}

	return &driver.ScraperDestination{
		AMP: (*driver.AMPDestination)(d.AMP), CloudWatch: (*driver.CloudWatchDestination)(d.CloudWatch),
	}
}

func destinationToWire(d driver.ScraperDestination) destinationJSON {
	return destinationJSON{AMP: (*ampDestinationJSON)(d.AMP), CloudWatch: (*cloudWatchDestinationJSON)(d.CloudWatch)}
}

func exporterToDriver(e *exporterJSON) driver.ScraperExporter {
	return driver.ScraperExporter{
		OpenSearch: (*driver.OpenSearchExporter)(e.OpenSearch), Kafka: (*driver.KafkaExporter)(e.Kafka),
	}
}

func exporterToWire(e *driver.ScraperExporter) exporterJSON {
	return exporterJSON{OpenSearch: (*openSearchExporterJSON)(e.OpenSearch), Kafka: (*kafkaExporterJSON)(e.Kafka)}
}
