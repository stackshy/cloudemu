package driver

import "time"

// ListScrapers filter keys.
const (
	ScraperFilterStatus         = "status"
	ScraperFilterSourceArn      = "sourceArn"
	ScraperFilterDestinationArn = "destinationArn"
	ScraperFilterAlias          = "alias"
)

// Scraper component types that can be logged.
const (
	ComponentServiceDiscovery = "SERVICE_DISCOVERY"
	ComponentCollector        = "COLLECTOR"
	ComponentExporter         = "EXPORTER"
)

// EKSSource is an Amazon EKS cluster a scraper collects from.
type EKSSource struct {
	ClusterArn       string
	SubnetIDs        []string
	SecurityGroupIDs []string
}

// VPCSource is the VPC networking a scraper uses to reach a non-EKS source such
// as an Amazon MSK cluster.
type VPCSource struct {
	SubnetIDs        []string
	SecurityGroupIDs []string
}

// ScraperSource is where a scraper collects metrics. Exactly one member is set.
type ScraperSource struct {
	EKS *EKSSource
	VPC *VPCSource
}

// AMPDestination is an APS workspace that receives metrics.
type AMPDestination struct {
	WorkspaceArn string
}

// CloudWatchDestination is a CloudWatch dataset that receives metrics.
type CloudWatchDestination struct {
	DatasetArn string
}

// ScraperDestination is where a scraper sends metrics: an APS workspace or a
// CloudWatch dataset. Exactly one member is set.
type ScraperDestination struct {
	AMP        *AMPDestination
	CloudWatch *CloudWatchDestination
}

// OpenSearchExporter collects metrics from an OpenSearch Service domain.
type OpenSearchExporter struct {
	DomainArn string
}

// KafkaExporter collects metrics from an Amazon MSK cluster. The filters are
// anchored regular expressions; empty selects everything.
type KafkaExporter struct {
	ClusterArn          string
	TopicFilter         string
	ConsumerGroupFilter string
}

// ScraperExporter is a managed exporter run by a scraper. Exactly one member is
// set.
type ScraperExporter struct {
	OpenSearch *OpenSearchExporter
	Kafka      *KafkaExporter
}

// ScraperRoleConfiguration is the pair of roles used for cross-account scraping.
type ScraperRoleConfiguration struct {
	SourceRoleArn string
	TargetRoleArn string
}

// Scraper is an APS managed collector. ConfigurationBlob is the base64 scrape
// configuration the caller sent, carried verbatim. The emulator stores the
// scraper but does not collect metrics.
type Scraper struct {
	ScraperID         string
	Arn               string
	Alias             string
	RoleArn           string
	Status            string
	ConfigurationBlob string
	Source            ScraperSource
	Destination       ScraperDestination
	Exporters         []ScraperExporter
	RoleConfiguration *ScraperRoleConfiguration
	CreatedAt         time.Time
	LastModifiedAt    time.Time
	Tags              map[string]string

	Logging *ScraperLoggingConfiguration
}

// CreateScraperInput is the input to CreateScraper. AliasSet reports that the
// request names an alias: an empty Alias is then an error.
type CreateScraperInput struct {
	Alias             string
	AliasSet          bool
	ConfigurationBlob string
	Source            ScraperSource
	Destination       ScraperDestination
	Exporters         []ScraperExporter
	RoleConfiguration *ScraperRoleConfiguration
	ClientToken       string
	Tags              map[string]string
}

// UpdateScraperInput is the input to UpdateScraper. An empty or nil member is
// left unchanged, except that a new Destination without a RoleConfiguration
// drops the scraper's role configuration, and a non-nil empty Exporters removes
// the exporter. AliasSet reports that the request names an alias: an empty Alias
// is then an error.
type UpdateScraperInput struct {
	ScraperID         string
	Alias             string
	AliasSet          bool
	ConfigurationBlob string
	Destination       *ScraperDestination
	Exporters         []ScraperExporter
	RoleConfiguration *ScraperRoleConfiguration
}

// ScraperComponent is one scraper component whose logs are delivered.
type ScraperComponent struct {
	Type    string
	Options map[string]string
}

// ScraperLoggingConfiguration is the logging configuration of a scraper.
type ScraperLoggingConfiguration struct {
	LogGroupArn string
	Components  []ScraperComponent
	Status      string
	CreatedAt   time.Time
	ModifiedAt  time.Time
}

// UpdateScraperLoggingConfigurationInput is the input to
// UpdateScraperLoggingConfiguration, which creates the configuration when the
// scraper has none. A nil Components logs every component.
type UpdateScraperLoggingConfigurationInput struct {
	ScraperID   string
	LogGroupArn string
	Components  []ScraperComponent
}
