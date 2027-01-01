package servicebus

import (
	"time"

	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// namespaceResource is the ARM JSON shape for Microsoft.ServiceBus/namespaces.
type namespaceResource struct {
	ID         string              `json:"id"`
	Name       string              `json:"name"`
	Type       string              `json:"type"`
	Location   string              `json:"location"`
	Tags       map[string]string   `json:"tags,omitempty"`
	SKU        *sbSKU              `json:"sku,omitempty"`
	SystemData *systemData         `json:"systemData,omitempty"`
	Properties namespaceProperties `json:"properties"`
}

type namespaceProperties struct {
	ProvisioningState  string     `json:"provisioningState"`
	Status             string     `json:"status,omitempty"`
	ServiceBusEndpoint string     `json:"serviceBusEndpoint,omitempty"`
	MetricID           string     `json:"metricId,omitempty"`
	CreatedAt          *time.Time `json:"createdAt,omitempty"`
	UpdatedAt          *time.Time `json:"updatedAt,omitempty"`
	MinimumTLSVersion  string     `json:"minimumTlsVersion,omitempty"`
	// PublicNetworkAccess, DisableLocalAuth, ZoneRedundant and
	// PremiumMessagingPartitions echo the stored namespace settings.
	PublicNetworkAccess        string `json:"publicNetworkAccess,omitempty"`
	DisableLocalAuth           bool   `json:"disableLocalAuth"`
	ZoneRedundant              bool   `json:"zoneRedundant"`
	PremiumMessagingPartitions int    `json:"premiumMessagingPartitions,omitempty"`
}

// namespaceSettings is the wire form of mqdriver.AzureNamespaceSettings. The
// *Settings types below and sbSKU mirror their driver types field by field, so
// each converts to it directly.
type namespaceSettings struct {
	MinimumTLSVersion          string `json:"minimumTlsVersion,omitempty"`
	PublicNetworkAccess        string `json:"publicNetworkAccess,omitempty"`
	DisableLocalAuth           *bool  `json:"disableLocalAuth,omitempty"`
	ZoneRedundant              *bool  `json:"zoneRedundant,omitempty"`
	PremiumMessagingPartitions *int   `json:"premiumMessagingPartitions,omitempty"`
}

type sbSKU struct {
	Name     string `json:"name,omitempty"`
	Tier     string `json:"tier,omitempty"`
	Capacity *int   `json:"capacity,omitempty"`
}

type systemData struct {
	CreatedAt      *time.Time `json:"createdAt,omitempty"`
	CreatedByType  string     `json:"createdByType,omitempty"`
	LastModifiedAt *time.Time `json:"lastModifiedAt,omitempty"`
}

// queueResource is the ARM JSON shape for Microsoft.ServiceBus/namespaces/queues.
type queueResource struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Type       string          `json:"type"`
	Properties queueProperties `json:"properties"`
}

type queueProperties struct {
	queueSettings
	CountDetails *countDetails `json:"countDetails,omitempty"`
	MessageCount int64         `json:"messageCount"`
	SizeInBytes  int64         `json:"sizeInBytes"`
	CreatedAt    time.Time     `json:"createdAt"`
	UpdatedAt    time.Time     `json:"updatedAt"`
	AccessedAt   time.Time     `json:"accessedAt"`
}

type queueSettings struct {
	Status                              string                            `json:"status,omitempty"`
	MaxSizeInMegabytes                  int32                             `json:"maxSizeInMegabytes,omitempty"`
	MaxDeliveryCount                    int32                             `json:"maxDeliveryCount,omitempty"`
	MaxMessageSizeInKilobytes           int64                             `json:"maxMessageSizeInKilobytes,omitempty"`
	LockDuration                        string                            `json:"lockDuration,omitempty"`
	DefaultMessageTimeToLive            string                            `json:"defaultMessageTimeToLive,omitempty"`
	AutoDeleteOnIdle                    string                            `json:"autoDeleteOnIdle,omitempty"`
	DuplicateDetectionHistoryTimeWindow string                            `json:"duplicateDetectionHistoryTimeWindow,omitempty"`
	ForwardTo                           string                            `json:"forwardTo,omitempty"`
	ForwardDeadLetteredTo               string                            `json:"forwardDeadLetteredMessagesTo,omitempty"`
	UserMetadata                        string                            `json:"-"`
	RequiresDuplicateDetection          bool                              `json:"requiresDuplicateDetection"`
	RequiresSession                     bool                              `json:"requiresSession"`
	DeadLetteringOnExpiration           bool                              `json:"deadLetteringOnMessageExpiration"`
	EnablePartitioning                  bool                              `json:"enablePartitioning"`
	EnableExpress                       bool                              `json:"enableExpress"`
	EnableBatchedOperations             *bool                             `json:"enableBatchedOperations,omitempty"`
	AuthorizationRules                  []mqdriver.AzureAuthorizationRule `json:"-"`
}

type countDetails struct {
	ActiveMessageCount             int64 `json:"activeMessageCount"`
	DeadLetterMessageCount         int64 `json:"deadLetterMessageCount"`
	ScheduledMessageCount          int64 `json:"scheduledMessageCount"`
	TransferMessageCount           int64 `json:"transferMessageCount"`
	TransferDeadLetterMessageCount int64 `json:"transferDeadLetterMessageCount"`
}

// topicResource is the ARM JSON shape for .../namespaces/topics.
type topicResource struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Type       string          `json:"type"`
	Properties topicProperties `json:"properties"`
}

type topicProperties struct {
	topicSettings
	CountDetails      *countDetails `json:"countDetails,omitempty"`
	SubscriptionCount int           `json:"subscriptionCount"`
	SizeInBytes       int64         `json:"sizeInBytes"`
	CreatedAt         time.Time     `json:"createdAt"`
	UpdatedAt         time.Time     `json:"updatedAt"`
	AccessedAt        time.Time     `json:"accessedAt"`
}

type topicSettings struct {
	Status                              string                            `json:"status,omitempty"`
	MaxMessageSizeInKilobytes           int64                             `json:"maxMessageSizeInKilobytes,omitempty"`
	MaxSizeInMegabytes                  int32                             `json:"maxSizeInMegabytes,omitempty"`
	DefaultMessageTimeToLive            string                            `json:"defaultMessageTimeToLive,omitempty"`
	AutoDeleteOnIdle                    string                            `json:"autoDeleteOnIdle,omitempty"`
	DuplicateDetectionHistoryTimeWindow string                            `json:"duplicateDetectionHistoryTimeWindow,omitempty"`
	UserMetadata                        string                            `json:"-"`
	RequiresDuplicateDetection          bool                              `json:"requiresDuplicateDetection"`
	EnablePartitioning                  bool                              `json:"enablePartitioning"`
	EnableExpress                       bool                              `json:"enableExpress"`
	EnableBatchedOperations             *bool                             `json:"enableBatchedOperations,omitempty"`
	SupportOrdering                     bool                              `json:"supportOrdering"`
	AuthorizationRules                  []mqdriver.AzureAuthorizationRule `json:"-"`
}

// subscriptionResource is the ARM JSON shape for .../topics/subscriptions.
type subscriptionResource struct {
	ID         string                 `json:"id"`
	Name       string                 `json:"name"`
	Type       string                 `json:"type"`
	Properties subscriptionProperties `json:"properties"`
}

type subscriptionProperties struct {
	subscriptionSettings
	CountDetails *countDetails `json:"countDetails,omitempty"`
	MessageCount int64         `json:"messageCount"`
	CreatedAt    time.Time     `json:"createdAt"`
	UpdatedAt    time.Time     `json:"updatedAt"`
	AccessedAt   time.Time     `json:"accessedAt"`
}

type subscriptionSettings struct {
	Status                     string                      `json:"status,omitempty"`
	MaxDeliveryCount           int32                       `json:"maxDeliveryCount,omitempty"`
	LockDuration               string                      `json:"lockDuration,omitempty"`
	DefaultMessageTimeToLive   string                      `json:"defaultMessageTimeToLive,omitempty"`
	AutoDeleteOnIdle           string                      `json:"autoDeleteOnIdle,omitempty"`
	RequiresSession            bool                        `json:"requiresSession"`
	DeadLetteringOnExpiration  bool                        `json:"deadLetteringOnMessageExpiration"`
	DeadLetteringOnFilterError *bool                       `json:"deadLetteringOnFilterEvaluationExceptions,omitempty"`
	EnableBatchedOperations    *bool                       `json:"enableBatchedOperations,omitempty"`
	ForwardTo                  string                      `json:"forwardTo,omitempty"`
	ForwardDeadLetteredTo      string                      `json:"forwardDeadLetteredMessagesTo,omitempty"`
	UserMetadata               string                      `json:"-"`
	DefaultRuleName            string                      `json:"-"`
	DefaultRule                *mqdriver.AzureRuleSettings `json:"-"`
}

// ruleResource is the ARM JSON shape for .../subscriptions/rules.
type ruleResource struct {
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	Type       string         `json:"type"`
	Properties ruleProperties `json:"properties"`
}

// authRuleResource is the ARM JSON shape for an authorization rule at
// namespace, queue or topic scope.
type authRuleResource struct {
	ID         string             `json:"id"`
	Name       string             `json:"name"`
	Type       string             `json:"type"`
	Location   string             `json:"location,omitempty"`
	Properties authRuleProperties `json:"properties"`
}

type authRuleProperties struct {
	Rights []string `json:"rights"`
}

// accessKeys is the ARM JSON shape returned by listKeys / regenerateKeys.
type accessKeys struct {
	PrimaryConnectionString   string `json:"primaryConnectionString"`
	SecondaryConnectionString string `json:"secondaryConnectionString"`
	PrimaryKey                string `json:"primaryKey"`
	SecondaryKey              string `json:"secondaryKey"`
	KeyName                   string `json:"keyName"`
}

// checkNameResult is the ARM JSON shape for CheckNameAvailability.
type checkNameResult struct {
	NameAvailable bool   `json:"nameAvailable"`
	Reason        string `json:"reason"`
	Message       string `json:"message"`
}

// listResponse is the {value: [...]} envelope ARM uses for collection responses.
type listResponse struct {
	Value    []any  `json:"value"`
	NextLink string `json:"nextLink,omitempty"`
}

// Request bodies decoded from PUT/POST payloads.

type namespaceRequest struct {
	Location   string             `json:"location"`
	Tags       map[string]string  `json:"tags,omitempty"`
	SKU        *sbSKU             `json:"sku,omitempty"`
	Properties *namespaceSettings `json:"properties,omitempty"`
}

type createQueueRequest struct {
	Properties queueSettings `json:"properties"`
}

type createTopicRequest struct {
	Properties topicSettings `json:"properties"`
}

type createSubscriptionRequest struct {
	Properties subscriptionSettings `json:"properties"`
}

type createRuleRequest struct {
	Properties ruleProperties `json:"properties"`
}

type createAuthRuleRequest struct {
	Properties authRuleProperties `json:"properties"`
}

type regenerateKeysRequest struct {
	KeyType string `json:"keyType"`
	Key     string `json:"key,omitempty"`
}

type checkNameRequest struct {
	Name string `json:"name"`
}
