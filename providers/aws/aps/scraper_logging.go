package aps

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

func scraperLoggingNotFound(scraperID string) error {
	return notFound(kindScraper, scraperID, "logging configuration not found for scraper %s", scraperID)
}

func (m *Mock) viewScraperLogging(l *driver.ScraperLoggingConfiguration) *driver.ScraperLoggingConfiguration {
	out := clone(l)
	out.Components = copyComponents(l.Components)
	out.Status = m.observe(l.Status, l.ModifiedAt.After(l.CreatedAt), l.ModifiedAt)

	return out
}

// checkLoggingSettled refuses a change of a logging configuration that is still
// CREATING or UPDATING.
func (m *Mock) checkLoggingSettled(scraperID string, l *driver.ScraperLoggingConfiguration) error {
	if status := m.viewScraperLogging(l).Status; status != driver.StatusActive {
		return conflict(kindScraper, scraperID,
			"the logging configuration of scraper %s is in the %s state, it must be ACTIVE", scraperID, status)
	}

	return nil
}

// checkComponents validates the components to log, defaulting to all of them.
func checkComponents(in []driver.ScraperComponent) ([]driver.ScraperComponent, error) {
	if in == nil {
		return []driver.ScraperComponent{
			{Type: driver.ComponentServiceDiscovery}, {Type: driver.ComponentCollector}, {Type: driver.ComponentExporter},
		}, nil
	}

	if len(in) == 0 {
		return nil, validation("scraperComponents", "scraperComponents must have at least one entry")
	}

	seen := map[string]bool{}

	for i := range in {
		t := in[i].Type

		switch t {
		case driver.ComponentServiceDiscovery, driver.ComponentCollector, driver.ComponentExporter:
		default:
			return nil, validation("scraperComponents", "invalid component type %q, use SERVICE_DISCOVERY, COLLECTOR or EXPORTER", t)
		}

		if seen[t] {
			return nil, validation("scraperComponents", "component type %s is repeated", t)
		}

		seen[t] = true
	}

	return copyComponents(in), nil
}

// UpdateScraperLoggingConfiguration sets the scraper's logging configuration,
// creating it if there is none. The API has no separate create operation.
func (m *Mock) UpdateScraperLoggingConfiguration(
	ctx context.Context, in *driver.UpdateScraperLoggingConfigurationInput,
) (*driver.ScraperLoggingConfiguration, error) {
	if err := checkClientToken(ctx, ""); err != nil {
		return nil, err
	}

	if err := checkLogGroupArn(in.LogGroupArn); err != nil {
		return nil, err
	}

	components, err := checkComponents(in.Components)
	if err != nil {
		return nil, err
	}

	var result *driver.ScraperLoggingConfiguration

	err = m.changeScraper(in.ScraperID, func(s *driver.Scraper) error {
		now := m.now()
		cfg := &driver.ScraperLoggingConfiguration{
			LogGroupArn: in.LogGroupArn, Components: components, Status: driver.StatusActive, CreatedAt: now, ModifiedAt: now,
		}

		if s.Logging != nil {
			if settledErr := m.checkLoggingSettled(in.ScraperID, s.Logging); settledErr != nil {
				return settledErr
			}

			cfg.CreatedAt = s.Logging.CreatedAt
		}

		s.Logging = cfg
		result = m.viewScraperLogging(cfg)

		return nil
	})

	return result, err
}

// DescribeScraperLoggingConfiguration returns a copy of the scraper's logging
// configuration.
func (m *Mock) DescribeScraperLoggingConfiguration(
	_ context.Context, scraperID string,
) (*driver.ScraperLoggingConfiguration, error) {
	s, err := m.getScraper(scraperID)
	if err != nil {
		return nil, err
	}

	if s.Logging == nil {
		return nil, scraperLoggingNotFound(scraperID)
	}

	return m.viewScraperLogging(s.Logging), nil
}

// DeleteScraperLoggingConfiguration removes the scraper's logging configuration.
func (m *Mock) DeleteScraperLoggingConfiguration(ctx context.Context, scraperID string) error {
	if err := checkClientToken(ctx, ""); err != nil {
		return err
	}

	return m.changeScraper(scraperID, func(s *driver.Scraper) error {
		if s.Logging == nil {
			return scraperLoggingNotFound(scraperID)
		}

		if err := m.checkLoggingSettled(scraperID, s.Logging); err != nil {
			return err
		}

		s.Logging = nil

		return nil
	})
}
