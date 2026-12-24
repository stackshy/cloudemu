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

// serveDefaultScraperConfiguration handles GET /scraperconfiguration.
func (h *Handler) serveDefaultScraperConfiguration(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)

		return
	}

	blob, err := h.aps.GetDefaultScraperConfiguration(r.Context())
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusOK, map[string]string{subConfiguration: blob})
}

func (h *Handler) createScraper(w http.ResponseWriter, r *http.Request) {
	var req scraperRequest
	if !decodeBody(w, r, &req) {
		return
	}

	in := &driver.CreateScraperInput{
		Alias:             req.Alias,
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

	s, err := h.aps.CreateScraper(r.Context(), in)
	writeScraper(w, s, err)
}

func (h *Handler) updateScraper(w http.ResponseWriter, r *http.Request, id string) {
	var req scraperRequest
	if !decodeBody(w, r, &req) {
		return
	}

	s, err := h.aps.UpdateScraper(r.Context(), &driver.UpdateScraperInput{
		ScraperID:         id,
		Alias:             req.Alias,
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

	page, ok := pageParam(w, q)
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

func destinationToDriver(d *destinationJSON) *driver.ScraperDestination {
	if d == nil {
		return nil
	}

	out := &driver.ScraperDestination{}
	if d.AMP != nil {
		out.WorkspaceArn = d.AMP.WorkspaceArn
	}

	if d.CloudWatch != nil {
		out.DatasetArn = d.CloudWatch.DatasetArn
	}

	return out
}

func destinationToWire(d driver.ScraperDestination) destinationJSON {
	if d.DatasetArn != "" {
		return destinationJSON{CloudWatch: &cloudWatchDestinationJSON{DatasetArn: d.DatasetArn}}
	}

	return destinationJSON{AMP: &ampDestinationJSON{WorkspaceArn: d.WorkspaceArn}}
}

func exporterToDriver(e *exporterJSON) driver.ScraperExporter {
	out := driver.ScraperExporter{Kafka: (*driver.KafkaExporter)(e.Kafka)}
	if e.OpenSearch != nil {
		out.OpenSearchDomainArn = e.OpenSearch.DomainArn
	}

	return out
}

func exporterToWire(e *driver.ScraperExporter) exporterJSON {
	if e.Kafka != nil {
		return exporterJSON{Kafka: (*kafkaExporterJSON)(e.Kafka)}
	}

	return exporterJSON{OpenSearch: &openSearchExporterJSON{DomainArn: e.OpenSearchDomainArn}}
}
