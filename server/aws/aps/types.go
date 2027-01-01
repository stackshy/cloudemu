package aps

// The JSON shapes of the APS API that carry nested structures. Each union is a
// struct of optional members; the driver checks that exactly one is present.

type statusJSON struct {
	StatusCode string `json:"statusCode"`
}

type cloudWatchLogsJSON struct {
	LogGroupArn string `json:"logGroupArn"`
}

type queryFiltersJSON struct {
	QSPThreshold *int64 `json:"qspThreshold,omitempty"`
}

type queryDestinationJSON struct {
	CloudWatchLogs cloudWatchLogsJSON `json:"cloudWatchLogs"`
	Filters        queryFiltersJSON   `json:"filters"`
}

type queryLoggingRequest struct {
	Destinations []queryDestinationJSON `json:"destinations"`
	ClientToken  string                 `json:"clientToken"`
}

type queryLoggingJSON struct {
	Status       statusJSON             `json:"status"`
	Workspace    string                 `json:"workspace"`
	Destinations []queryDestinationJSON `json:"destinations"`
	CreatedAt    *float64               `json:"createdAt"`
	ModifiedAt   *float64               `json:"modifiedAt"`
}

type labelSetLimitsJSON struct {
	MaxSeries *int64 `json:"maxSeries,omitempty"`
}

type labelSetJSON struct {
	LabelSet map[string]string   `json:"labelSet"`
	Limits   *labelSetLimitsJSON `json:"limits"`
}

// workspaceConfigurationRequest is UpdateWorkspaceConfiguration's body. An empty
// limitsPerLabelSet stays a non-nil slice, which clears the list.
type workspaceConfigurationRequest struct {
	RetentionPeriodInDays         *int32         `json:"retentionPeriodInDays"`
	OutOfOrderTimeWindowInSeconds *int32         `json:"outOfOrderTimeWindowInSeconds"`
	RuleQueryOffsetInSeconds      *int32         `json:"ruleQueryOffsetInSeconds"`
	LimitsPerLabelSet             []labelSetJSON `json:"limitsPerLabelSet"`
}

type workspaceConfigurationJSON struct {
	Status                        statusJSON     `json:"status"`
	RetentionPeriodInDays         int32          `json:"retentionPeriodInDays"`
	OutOfOrderTimeWindowInSeconds int32          `json:"outOfOrderTimeWindowInSeconds"`
	RuleQueryOffsetInSeconds      int32          `json:"ruleQueryOffsetInSeconds"`
	LimitsPerLabelSet             []labelSetJSON `json:"limitsPerLabelSet"`
}

type putPolicyRequest struct {
	PolicyDocument string `json:"policyDocument"`
	RevisionID     string `json:"revisionId"`
	ClientToken    string `json:"clientToken"`
}

// policyJSON is a resource policy. The put response leaves PolicyDocument out.
type policyJSON struct {
	PolicyDocument string `json:"policyDocument,omitempty"`
	PolicyStatus   string `json:"policyStatus"`
	RevisionID     string `json:"revisionId"`
}

type missingDataJSON struct {
	MarkAsAnomaly *bool `json:"markAsAnomaly,omitempty"`
	Skip          *bool `json:"skip,omitempty"`
}

type ignoreNearExpectedJSON struct {
	Amount *float64 `json:"amount,omitempty"`
	Ratio  *float64 `json:"ratio,omitempty"`
}

type randomCutForestJSON struct {
	Query                       string                  `json:"query"`
	ShingleSize                 *int32                  `json:"shingleSize,omitempty"`
	SampleSize                  *int32                  `json:"sampleSize,omitempty"`
	IgnoreNearExpectedFromAbove *ignoreNearExpectedJSON `json:"ignoreNearExpectedFromAbove,omitempty"`
	IgnoreNearExpectedFromBelow *ignoreNearExpectedJSON `json:"ignoreNearExpectedFromBelow,omitempty"`
}

type detectorConfigurationJSON struct {
	RandomCutForest *randomCutForestJSON `json:"randomCutForest,omitempty"`
}

// detectorRequest is the body of CreateAnomalyDetector and PutAnomalyDetector;
// the latter has no alias or tags.
type detectorRequest struct {
	Alias                       string                    `json:"alias"`
	EvaluationIntervalInSeconds *int32                    `json:"evaluationIntervalInSeconds"`
	MissingDataAction           *missingDataJSON          `json:"missingDataAction"`
	Configuration               detectorConfigurationJSON `json:"configuration"`
	Labels                      map[string]string         `json:"labels"`
	ClientToken                 string                    `json:"clientToken"`
	Tags                        map[string]string         `json:"tags"`
}

// detectorResultJSON answers CreateAnomalyDetector and PutAnomalyDetector.
type detectorResultJSON struct {
	AnomalyDetectorID string            `json:"anomalyDetectorId"`
	Arn               string            `json:"arn"`
	Status            statusJSON        `json:"status"`
	Tags              map[string]string `json:"tags,omitempty"`
}

type detectorListJSON struct {
	AnomalyDetectors []detectorSummaryJSON `json:"anomalyDetectors"`
	NextToken        string                `json:"nextToken,omitempty"`
}

// detectorSummaryJSON is an anomaly detector in ListAnomalyDetectors.
type detectorSummaryJSON struct {
	Arn               string            `json:"arn"`
	AnomalyDetectorID string            `json:"anomalyDetectorId"`
	Alias             string            `json:"alias"`
	Status            statusJSON        `json:"status"`
	CreatedAt         *float64          `json:"createdAt"`
	ModifiedAt        *float64          `json:"modifiedAt"`
	Tags              map[string]string `json:"tags,omitempty"`
}

// detectorJSON is an anomaly detector in DescribeAnomalyDetector.
type detectorJSON struct {
	detectorSummaryJSON

	EvaluationIntervalInSeconds int32                     `json:"evaluationIntervalInSeconds"`
	MissingDataAction           *missingDataJSON          `json:"missingDataAction,omitempty"`
	Configuration               detectorConfigurationJSON `json:"configuration"`
	Labels                      map[string]string         `json:"labels,omitempty"`
}

type scrapeConfigurationJSON struct {
	ConfigurationBlob string `json:"configurationBlob"`
}

type eksSourceJSON struct {
	ClusterArn       string   `json:"clusterArn"`
	SubnetIDs        []string `json:"subnetIds"`
	SecurityGroupIDs []string `json:"securityGroupIds,omitempty"`
}

type vpcSourceJSON struct {
	SubnetIDs        []string `json:"subnetIds"`
	SecurityGroupIDs []string `json:"securityGroupIds"`
}

type sourceJSON struct {
	EKS *eksSourceJSON `json:"eksConfiguration,omitempty"`
	VPC *vpcSourceJSON `json:"vpcConfiguration,omitempty"`
}

type ampDestinationJSON struct {
	WorkspaceArn string `json:"workspaceArn"`
}

type cloudWatchDestinationJSON struct {
	DatasetArn string `json:"datasetArn"`
}

type destinationJSON struct {
	AMP        *ampDestinationJSON        `json:"ampConfiguration,omitempty"`
	CloudWatch *cloudWatchDestinationJSON `json:"cloudWatchConfiguration,omitempty"`
}

type openSearchExporterJSON struct {
	DomainArn string `json:"domainArn"`
}

type kafkaExporterJSON struct {
	ClusterArn          string `json:"clusterArn"`
	TopicFilter         string `json:"topicFilter,omitempty"`
	ConsumerGroupFilter string `json:"consumerGroupFilter,omitempty"`
}

type exporterJSON struct {
	OpenSearch *openSearchExporterJSON `json:"openSearchConfiguration,omitempty"`
	Kafka      *kafkaExporterJSON      `json:"kafkaConfiguration,omitempty"`
}

type roleConfigurationJSON struct {
	SourceRoleArn string `json:"sourceRoleArn,omitempty"`
	TargetRoleArn string `json:"targetRoleArn,omitempty"`
}

// scraperRequest is the body of CreateScraper and UpdateScraper; the latter has
// no source or tags.
type scraperRequest struct {
	Alias               *string                 `json:"alias"`
	ScrapeConfiguration scrapeConfigurationJSON `json:"scrapeConfiguration"`
	Source              sourceJSON              `json:"source"`
	Destination         *destinationJSON        `json:"destination"`
	Exporters           []exporterJSON          `json:"exporters"`
	RoleConfiguration   *roleConfigurationJSON  `json:"roleConfiguration"`
	ClientToken         string                  `json:"clientToken"`
	Tags                map[string]string       `json:"tags"`
}

// scraperResultJSON answers create, update and delete; delete sets only the id
// and status.
type scraperResultJSON struct {
	ScraperID string            `json:"scraperId"`
	Arn       string            `json:"arn,omitempty"`
	Status    statusJSON        `json:"status"`
	Tags      map[string]string `json:"tags,omitempty"`
}

// scraperJSON is a scraper in DescribeScraper, and in ListScrapers without its
// scrape configuration.
type scraperJSON struct {
	Alias               string                   `json:"alias,omitempty"`
	ScraperID           string                   `json:"scraperId"`
	Arn                 string                   `json:"arn"`
	RoleArn             string                   `json:"roleArn"`
	Status              statusJSON               `json:"status"`
	CreatedAt           *float64                 `json:"createdAt"`
	LastModifiedAt      *float64                 `json:"lastModifiedAt"`
	Tags                map[string]string        `json:"tags,omitempty"`
	ScrapeConfiguration *scrapeConfigurationJSON `json:"scrapeConfiguration,omitempty"`
	Source              sourceJSON               `json:"source"`
	Destination         destinationJSON          `json:"destination"`
	Exporters           []exporterJSON           `json:"exporters,omitempty"`
	RoleConfiguration   *roleConfigurationJSON   `json:"roleConfiguration,omitempty"`
}

type scraperListJSON struct {
	Scrapers  []scraperJSON `json:"scrapers"`
	NextToken string        `json:"nextToken,omitempty"`
}

type componentConfigJSON struct {
	Options map[string]string `json:"options,omitempty"`
}

type componentJSON struct {
	Type   string               `json:"type"`
	Config *componentConfigJSON `json:"config,omitempty"`
}

type scraperLogDestinationJSON struct {
	CloudWatchLogs *cloudWatchLogsJSON `json:"cloudWatchLogs,omitempty"`
}

type scraperLoggingRequest struct {
	LoggingDestination scraperLogDestinationJSON `json:"loggingDestination"`
	ScraperComponents  []componentJSON           `json:"scraperComponents"`
}

type scraperLoggingJSON struct {
	Status             statusJSON                `json:"status"`
	ScraperID          string                    `json:"scraperId"`
	LoggingDestination scraperLogDestinationJSON `json:"loggingDestination"`
	ScraperComponents  []componentJSON           `json:"scraperComponents"`
	ModifiedAt         *float64                  `json:"modifiedAt"`
}

// statusResponse is the body of the operations that answer with a status only.
type statusResponse struct {
	Status statusJSON `json:"status"`
}

func statusOnly(code string) statusResponse {
	return statusResponse{Status: statusJSON{StatusCode: code}}
}

// mapSlice converts a slice, keeping nil (absent) apart from empty.
func mapSlice[A, B any](in []A, f func(*A) B) []B {
	if in == nil {
		return nil
	}

	out := make([]B, len(in))
	for i := range in {
		out[i] = f(&in[i])
	}

	return out
}
