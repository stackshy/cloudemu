package aps

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/stackshy/cloudemu/v2/internal/idempotency"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

// Scraper limits. AWS documents the quota of scrapers per region but publishes
// no Service Quotas code for it.
const (
	maxScrapers           = 10
	maxScraperAliasLen    = 100
	maxScraperSubnets     = 5
	maxScraperGroups      = 5
	maxScraperExporters   = 1
	maxKafkaFilterLen     = 256
	maxNetworkIDLen       = 255
	maxFilterValues       = 20
	maxFilterValueLen     = 256
	scraperIDPrefix       = "s-"
	fieldSource           = "source"
	fieldDestination      = "destination"
	fieldExporters        = "exporters"
	scraperRoleSuffixSize = 15
)

// Service-linked role of a scraper. One with a role configuration uses the
// "Internal" variant.
const (
	scraperRolePath           = "role/aws-service-role/scraper.aps.amazonaws.com/"
	scraperRolePrefix         = "AWSServiceRoleForAmazonPrometheusScraper_"
	scraperInternalRolePrefix = "AWSServiceRoleForAmazonPrometheusScraperInternal_"
)

var (
	clusterArnPattern   = regexp.MustCompile(`^arn:aws[-a-z]*:eks:([-a-z0-9]+):\d{12}:cluster/.+$`)
	workspaceArnPattern = regexp.MustCompile(`^arn:aws[-a-z]*:aps:([-a-z0-9]+):(\d{12}):workspace/(.+)$`)
	datasetArnPattern   = regexp.MustCompile(`^arn:aws[-a-z]*:cloudwatch:[-a-z0-9]+:\d{12}:dataset/.+$`)
	domainArnPattern    = regexp.MustCompile(`^arn:aws[-a-z]*:es:[-a-z0-9]+:\d{12}:domain/.+$`)
	kafkaArnPattern     = regexp.MustCompile(`^arn:aws[-a-z]*:kafka:[-a-z0-9]+:\d{12}:cluster/.+$`)
	roleArnPattern      = regexp.MustCompile(`^arn:aws[-a-z]*:iam::\d{12}:role/.+$`)
	subnetPattern       = regexp.MustCompile(`^subnet-[0-9a-z]+$`)
	groupPattern        = regexp.MustCompile(`^sg-[0-9a-z]+$`)
)

func (m *Mock) viewScraper(s *driver.Scraper) *driver.Scraper {
	out := copyScraper(s)
	out.Status = m.observe(s.Status, s.LastModifiedAt.After(s.CreatedAt), s.LastModifiedAt)

	if s.Logging != nil {
		out.Logging = m.viewScraperLogging(s.Logging)
	}

	return &out
}

// updateScraper applies fn to a private deep copy of the scraper and stores the
// result if fn succeeds.
func (m *Mock) updateScraper(id string, fn func(s *driver.Scraper) error) error {
	var err error

	ok := m.scrapers.Update(id, func(s driver.Scraper) driver.Scraper {
		next := copyScraper(&s)
		if err = fn(&next); err != nil {
			return s
		}

		return next
	})
	if !ok {
		return scraperNotFound(id)
	}

	return err
}

// changeScraper is updateScraper for the operations that need the scraper to be
// ACTIVE: all but tagging, which has no ConflictException.
func (m *Mock) changeScraper(id string, fn func(s *driver.Scraper) error) error {
	return m.updateScraper(id, func(s *driver.Scraper) error {
		if err := checkSettled(kindScraper, id, m.viewScraper(s).Status); err != nil {
			return err
		}

		return fn(s)
	})
}

func (m *Mock) getScraper(id string) (driver.Scraper, error) {
	s, ok := m.scrapers.Get(id)
	if !ok {
		return driver.Scraper{}, scraperNotFound(id)
	}

	return s, nil
}

// scraperRoleARN returns the service-linked role ARN of a scraper. suffix is
// minted once per scraper, so the ARN only changes with the role configuration.
func (m *Mock) scraperRoleARN(suffix string, crossAccount bool) string {
	prefix := scraperRolePrefix
	if crossAccount {
		prefix = scraperInternalRolePrefix
	}

	return idgen.AWSARN("iam", "", m.opts.AccountID, scraperRolePath+prefix+suffix)
}

// CreateScraper creates a managed collector, directly in the ACTIVE state. A
// repeated ClientToken returns the scraper it created.
func (m *Mock) CreateScraper(ctx context.Context, in *driver.CreateScraperInput) (*driver.Scraper, error) {
	if err := checkClientToken(ctx, in.ClientToken); err != nil {
		return nil, err
	}

	if err := checkScraperAlias(in.Alias, in.AliasSet); err != nil {
		return nil, err
	}

	if err := m.checkSource(in.Source); err != nil {
		return nil, err
	}

	if err := checkTags(in.Tags); err != nil {
		return nil, err
	}

	now := m.now()

	return idempotency.Do(ctx, m.workspaceTokens, idempotency.Scoped(in.ClientToken, kindScraper), now, m.DescribeScraper,
		func() (*driver.Scraper, error) { return m.createScraper(in, now) },
		func(s *driver.Scraper) string { return s.ScraperID })
}

func (m *Mock) createScraper(in *driver.CreateScraperInput, now time.Time) (*driver.Scraper, error) {
	id := scraperIDPrefix + idgen.UUID()
	s := driver.Scraper{
		ScraperID:         id,
		Arn:               idgen.AWSARN("aps", m.opts.Region, m.opts.AccountID, kindScraper+"/"+id),
		Alias:             in.Alias,
		RoleArn:           m.scraperRoleARN(idgen.UUID()[:scraperRoleSuffixSize], in.RoleConfiguration != nil),
		Status:            driver.StatusActive,
		ConfigurationBlob: in.ConfigurationBlob,
		Source:            in.Source,
		Destination:       copyDestination(in.Destination),
		Exporters:         in.Exporters,
		RoleConfiguration: in.RoleConfiguration,
		CreatedAt:         now,
		LastModifiedAt:    now,
		Tags:              in.Tags,
	}

	if err := m.checkDestination(s.Destination); err != nil {
		return nil, err
	}

	if err := checkScraper(&s); err != nil {
		return nil, err
	}

	m.createMu.Lock()
	defer m.createMu.Unlock()

	if m.scrapers.Len() >= maxScrapers {
		return nil, quotaExceeded(kindScraper, id, "", "Limit exceeded. Maximum of %d scrapers per region per account.", maxScrapers)
	}

	m.scrapers.Set(id, copyScraper(&s))

	return m.viewScraper(&s), nil
}

// UpdateScraper changes the members present in the input. The source cannot be
// changed. A new destination without a role configuration drops the scraper's
// role configuration, returning it to its service-linked role.
func (m *Mock) UpdateScraper(ctx context.Context, in *driver.UpdateScraperInput) (*driver.Scraper, error) {
	if err := checkClientToken(ctx, ""); err != nil {
		return nil, err
	}

	if err := checkScraperAlias(in.Alias, in.AliasSet); err != nil {
		return nil, err
	}

	return updateOnce(ctx, m, []string{"update-scraper", in.ScraperID},
		func() (*driver.Scraper, error) { return m.DescribeScraper(ctx, in.ScraperID) },
		func() (*driver.Scraper, error) { return m.modifyScraper(in) })
}

func (m *Mock) modifyScraper(in *driver.UpdateScraperInput) (*driver.Scraper, error) {
	if _, err := m.getScraper(in.ScraperID); err != nil {
		return nil, err
	}

	if in.Destination != nil {
		if err := m.checkDestination(*in.Destination); err != nil {
			return nil, err
		}
	}

	var result *driver.Scraper

	err := m.changeScraper(in.ScraperID, func(s *driver.Scraper) error {
		if in.Alias != "" {
			s.Alias = in.Alias
		}

		if in.ConfigurationBlob != "" {
			s.ConfigurationBlob = in.ConfigurationBlob
		}

		if in.Exporters != nil {
			s.Exporters = copyExporters(in.Exporters)
		}

		m.updateScraperTarget(s, in)

		if err := checkScraper(s); err != nil {
			return err
		}

		s.LastModifiedAt = m.now()
		result = m.viewScraper(s)

		return nil
	})

	return result, err
}

// updateScraperTarget applies the destination and the roles used to reach it.
func (m *Mock) updateScraperTarget(s *driver.Scraper, in *driver.UpdateScraperInput) {
	if in.Destination == nil && in.RoleConfiguration == nil {
		return
	}

	if in.Destination != nil {
		s.Destination = copyDestination(*in.Destination)
	}

	s.RoleConfiguration = clone(in.RoleConfiguration)
	suffix := s.RoleArn[strings.LastIndex(s.RoleArn, "_")+1:]
	s.RoleArn = m.scraperRoleARN(suffix, s.RoleConfiguration != nil)
}

// DescribeScraper returns a copy of a scraper.
func (m *Mock) DescribeScraper(_ context.Context, scraperID string) (*driver.Scraper, error) {
	s, err := m.getScraper(scraperID)
	if err != nil {
		return nil, err
	}

	return m.viewScraper(&s), nil
}

// DeleteScraper removes a scraper and its logging configuration, and returns it
// as it was, in the DELETING state.
func (m *Mock) DeleteScraper(ctx context.Context, scraperID string) (*driver.Scraper, error) {
	if err := checkClientToken(ctx, ""); err != nil {
		return nil, err
	}

	s, err := m.getScraper(scraperID)
	if err != nil {
		return nil, err
	}

	if !m.scrapers.Delete(scraperID) {
		return nil, scraperNotFound(scraperID)
	}

	out := copyScraper(&s)
	out.Status = driver.StatusDeleting

	return &out, nil
}

// ListScrapers returns a deterministic page of scrapers. Filter values of one
// key are OR'd together, and the keys are AND'd.
func (m *Mock) ListScrapers(
	_ context.Context, filters map[string][]string, page driver.Page,
) (scrapers []driver.Scraper, nextToken string, err error) {
	if err := checkPage(page); err != nil {
		return nil, "", err
	}

	if err := checkFilters(filters); err != nil {
		return nil, "", err
	}

	stored := m.scrapers.SortedValues()
	filtered := make([]driver.Scraper, 0, len(stored))

	for i := range stored {
		if s := m.viewScraper(&stored[i]); matchesFilters(s, filters) {
			filtered = append(filtered, *s)
		}
	}

	start, end, next := paginate(len(filtered), page)

	return filtered[start:end], next, nil
}

func checkFilters(filters map[string][]string) error {
	for key, values := range filters {
		switch key {
		case driver.ScraperFilterStatus, driver.ScraperFilterSourceArn, driver.ScraperFilterDestinationArn, driver.ScraperFilterAlias:
		default:
			return validation("filters", "unsupported filter key %q, use status, sourceArn, destinationArn or alias", key)
		}

		if len(values) == 0 || len(values) > maxFilterValues {
			return validation("filters", "filter %s must have 1 to %d values", key, maxFilterValues)
		}

		for _, v := range values {
			if v == "" || utf8.RuneCountInString(v) > maxFilterValueLen {
				return validation("filters", "a value of filter %s must be 1 to %d characters long", key, maxFilterValueLen)
			}
		}
	}

	return nil
}

func matchesFilters(s *driver.Scraper, filters map[string][]string) bool {
	var sourceArn string
	if s.Source.EKS != nil {
		sourceArn = s.Source.EKS.ClusterArn
	}

	var destinationArn string

	switch d := s.Destination; {
	case d.AMP != nil:
		destinationArn = d.AMP.WorkspaceArn
	case d.CloudWatch != nil:
		destinationArn = d.CloudWatch.DatasetArn
	}

	values := map[string]string{
		driver.ScraperFilterStatus:         s.Status,
		driver.ScraperFilterSourceArn:      sourceArn,
		driver.ScraperFilterDestinationArn: destinationArn,
		driver.ScraperFilterAlias:          s.Alias,
	}

	for key, wanted := range filters {
		if !slices.Contains(wanted, values[key]) {
			return false
		}
	}

	return true
}

// checkScraperAlias checks the optional alias of a scraper.
func checkScraperAlias(alias string, set bool) error {
	if alias == "" && !set {
		return nil
	}

	return checkAlias(alias, maxScraperAliasLen)
}

// checkScraper validates the roles, exporters and scrape configuration of a
// scraper, the last against the source and exporters it must agree with.
func checkScraper(s *driver.Scraper) error {
	if err := checkRoles(s.RoleConfiguration); err != nil {
		return err
	}

	if err := checkExporters(s.Exporters); err != nil {
		return err
	}

	return checkScrapeConfiguration(s.ConfigurationBlob, s.Source, s.Exporters)
}

func (m *Mock) checkSource(s driver.ScraperSource) error {
	if (s.EKS == nil) == (s.VPC == nil) {
		return validation(fieldSource, "source must have exactly one of eksConfiguration and vpcConfiguration")
	}

	if s.VPC != nil {
		if len(s.VPC.SecurityGroupIDs) == 0 {
			return validation("securityGroupIds", "securityGroupIds is required")
		}

		return checkNetworking(s.VPC.SubnetIDs, s.VPC.SecurityGroupIDs)
	}

	if arn := clusterArnPattern.FindStringSubmatch(s.EKS.ClusterArn); len(arn) == 0 || arn[1] != m.opts.Region {
		return validation("clusterArn", "clusterArn %q is not an Amazon EKS cluster ARN in region %s", s.EKS.ClusterArn, m.opts.Region)
	}

	return checkNetworking(s.EKS.SubnetIDs, s.EKS.SecurityGroupIDs)
}

func checkNetworking(subnets, groups []string) error {
	if len(subnets) == 0 || len(subnets) > maxScraperSubnets {
		return validation("subnetIds", "subnetIds must have 1 to %d entries", maxScraperSubnets)
	}

	if len(groups) > maxScraperGroups || (groups != nil && len(groups) == 0) {
		return validation("securityGroupIds", "securityGroupIds must have 1 to %d entries when present", maxScraperGroups)
	}

	if err := checkNetworkIDs("subnetIds", subnets, subnetPattern); err != nil {
		return err
	}

	return checkNetworkIDs("securityGroupIds", groups, groupPattern)
}

func checkNetworkIDs(field string, ids []string, pattern *regexp.Regexp) error {
	for _, id := range ids {
		if len(id) > maxNetworkIDLen || !pattern.MatchString(id) {
			return validation(field, "invalid id %q in %s", id, field)
		}
	}

	return nil
}

// checkDestination validates a destination. A workspace in this account must
// exist; one in another account cannot be looked up.
func (m *Mock) checkDestination(d driver.ScraperDestination) error {
	if (d.AMP == nil) == (d.CloudWatch == nil) {
		return validation(fieldDestination, "destination must have exactly one of ampConfiguration and cloudWatchConfiguration")
	}

	if d.CloudWatch != nil {
		if !datasetArnPattern.MatchString(d.CloudWatch.DatasetArn) {
			return validation("datasetArn", "datasetArn %q is not a CloudWatch dataset ARN", d.CloudWatch.DatasetArn)
		}

		return nil
	}

	arn := workspaceArnPattern.FindStringSubmatch(d.AMP.WorkspaceArn)
	if len(arn) == 0 || arn[1] != m.opts.Region {
		return validation("workspaceArn", "workspaceArn %q is not a workspace ARN in region %s", d.AMP.WorkspaceArn, m.opts.Region)
	}

	if account, id := arn[2], arn[3]; account == m.opts.AccountID && !m.workspaces.Has(id) {
		return workspaceNotFound(id)
	}

	return nil
}

func checkRoles(r *driver.ScraperRoleConfiguration) error {
	if r == nil {
		return nil
	}

	for _, arn := range []string{r.SourceRoleArn, r.TargetRoleArn} {
		if arn != "" && !roleArnPattern.MatchString(arn) {
			return validation("roleConfiguration", "%q is not an IAM role ARN", arn)
		}
	}

	return nil
}

func checkExporters(exporters []driver.ScraperExporter) error {
	if len(exporters) > maxScraperExporters {
		return validation(fieldExporters, "exporters must have at most %d entry", maxScraperExporters)
	}

	for i := range exporters {
		e := &exporters[i]

		switch {
		case (e.OpenSearch == nil) == (e.Kafka == nil):
			return validation(fieldExporters, "an exporter must have exactly one of openSearchConfiguration and kafkaConfiguration")
		case e.OpenSearch != nil && !domainArnPattern.MatchString(e.OpenSearch.DomainArn):
			return validation("domainArn", "domainArn %q is not an OpenSearch Service domain ARN", e.OpenSearch.DomainArn)
		case e.Kafka != nil:
			if err := checkKafkaExporter(e.Kafka); err != nil {
				return err
			}
		}
	}

	return nil
}

func checkKafkaExporter(k *driver.KafkaExporter) error {
	if !kafkaArnPattern.MatchString(k.ClusterArn) {
		return validation("clusterArn", "clusterArn %q is not an Amazon MSK cluster ARN", k.ClusterArn)
	}

	for field, filter := range map[string]string{"topicFilter": k.TopicFilter, "consumerGroupFilter": k.ConsumerGroupFilter} {
		if filter == "" {
			continue
		}

		_, err := regexp.Compile(filter)
		if err != nil || len(filter) > maxKafkaFilterLen || !strings.HasPrefix(filter, "^") || !strings.HasSuffix(filter, "$") {
			return validation(field, "%s must be a regular expression of at most %d characters that starts with ^ and ends with $",
				field, maxKafkaFilterLen)
		}
	}

	return nil
}
