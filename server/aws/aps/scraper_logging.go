package aps

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

// serveScraperLogging routes /scrapers/{id}/logging-configuration.
func (h *Handler) serveScraperLogging(w http.ResponseWriter, r *http.Request, scraperID string) {
	switch r.Method {
	case http.MethodPut:
		h.updateScraperLogging(w, r, scraperID)
	case http.MethodGet:
		h.describeScraperLogging(w, r, scraperID)
	case http.MethodDelete:
		h.deleteScraperLogging(w, r, scraperID)
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) updateScraperLogging(w http.ResponseWriter, r *http.Request, scraperID string) {
	var req scraperLoggingRequest

	ctx, ok := decodeBody(w, r, &req)
	if !ok {
		return
	}

	in := &driver.UpdateScraperLoggingConfigurationInput{
		ScraperID: scraperID,
		Components: mapSlice(req.ScraperComponents, func(c *componentJSON) driver.ScraperComponent {
			out := driver.ScraperComponent{Type: c.Type}
			if c.Config != nil {
				out.Options = c.Config.Options
			}

			return out
		}),
	}

	if logs := req.LoggingDestination.CloudWatchLogs; logs != nil {
		in.LogGroupArn = logs.LogGroupArn
	}

	cfg, err := h.aps.UpdateScraperLoggingConfiguration(ctx, in)
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusAccepted, statusOnly(cfg.Status))
}

func (h *Handler) describeScraperLogging(w http.ResponseWriter, r *http.Request, scraperID string) {
	cfg, err := h.aps.DescribeScraperLoggingConfiguration(r.Context(), scraperID)
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusOK, scraperLoggingJSON{
		Status:             statusJSON{StatusCode: cfg.Status},
		ScraperID:          scraperID,
		LoggingDestination: scraperLogDestinationJSON{CloudWatchLogs: &cloudWatchLogsJSON{LogGroupArn: cfg.LogGroupArn}},
		ScraperComponents: mapSlice(cfg.Components, func(c *driver.ScraperComponent) componentJSON {
			out := componentJSON{Type: c.Type}
			if len(c.Options) > 0 {
				out.Config = &componentConfigJSON{Options: c.Options}
			}

			return out
		}),
		ModifiedAt: epochOrNil(cfg.ModifiedAt),
	})
}

func (h *Handler) deleteScraperLogging(w http.ResponseWriter, r *http.Request, scraperID string) {
	if err := h.aps.DeleteScraperLoggingConfiguration(r.Context(), scraperID); err != nil {
		writeErr(w, err)

		return
	}

	w.WriteHeader(http.StatusAccepted)
}
