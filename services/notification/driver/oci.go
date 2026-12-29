package driver

import (
	"context"
	"errors"
)

// Lifecycle states ONS reports.
const (
	OCIStateActive  = "ACTIVE"
	OCIStatePending = "PENDING"
	OCIStateDeleted = "DELETED"
)

// ErrOCINoEtagMatch marks an if-match precondition that did not hold. It wraps a
// FailedPrecondition, so a portable caller still sees that code.
var ErrOCINoEtagMatch = errors.New("no etag match")

// OCITopicDetails is the OCI-only state of a topic; TopicInfo has no room for it.
type OCITopicDetails struct {
	ShortTopicID   string
	LifecycleState string
	TimeCreated    string
	Etag           string
	DefinedTags    map[string]map[string]string
}

// OCITopicFilter narrows and orders a topic listing as ListTopics of the OCI API
// does. An empty field selects every topic, in the order they were stored.
type OCITopicFilter struct {
	CompartmentID  string
	ID             string
	Name           string
	LifecycleState string
	SortBy         string
	SortOrder      string
}

// OCITopics is what the OCI API asks of a topic beyond Notification.
type OCITopics interface {
	// CreateOCITopic is CreateTopic for a caller that has to name the compartment.
	CreateOCITopic(ctx context.Context, cfg TopicConfig) (*TopicInfo, error)
	// FindOCITopics returns the topics filter selects, in its order. A key or
	// order OCI does not have is an InvalidArgument error.
	FindOCITopics(ctx context.Context, filter OCITopicFilter) ([]TopicInfo, error)
	// ChangeOCITopicCompartment moves a topic. A non-empty ifMatch has to be its
	// etag.
	ChangeOCITopicCompartment(ctx context.Context, id, compartmentID, ifMatch string) (*TopicInfo, error)
}

// OCIBackoffRetryPolicy is the retry schedule a delivery policy applies.
type OCIBackoffRetryPolicy struct {
	MaxRetryDuration int
	PolicyType       string
}

// OCIDeliveryPolicy is an ONS subscription's delivery configuration.
type OCIDeliveryPolicy struct {
	BackoffRetryPolicy *OCIBackoffRetryPolicy
}

// OCISubscriptionSpec describes an ONS subscription to create.
type OCISubscriptionSpec struct {
	TopicID       string
	CompartmentID string
	Protocol      string
	Endpoint      string
	Metadata      string
	FreeformTags  map[string]string
	DefinedTags   map[string]map[string]string
}

// OCISubscriptionPatch carries the mutable fields of a subscription. A nil field
// leaves the stored one alone. IfMatch, when set, must equal the stored etag.
type OCISubscriptionPatch struct {
	DeliveryPolicy *OCIDeliveryPolicy
	FreeformTags   map[string]string
	DefinedTags    map[string]map[string]string
	IfMatch        string
}

// OCISubscription is an ONS subscription in full.
type OCISubscription struct {
	ID             string
	TopicID        string
	CompartmentID  string
	Protocol       string
	Endpoint       string
	Metadata       string
	LifecycleState string
	// CreatedTime is epoch milliseconds, as ONS reports it.
	CreatedTime    int64
	DeliveryPolicy *OCIDeliveryPolicy
	Etag           string
	// ConfirmationToken is mailed to the endpoint by real ONS. The emulator
	// has no channel to deliver it on, so it is readable here instead.
	ConfirmationToken string
	FreeformTags      map[string]string
	DefinedTags       map[string]map[string]string
}

// OCIConfirmationResult is what ONS returns from ConfirmSubscription. The
// unsubscribe URL is built by the wire layer, which knows its own origin.
type OCIConfirmationResult struct {
	TopicName      string
	TopicID        string
	Endpoint       string
	SubscriptionID string
	Token          string
	Message        string
}

// OCIMessageSpec is a message to publish to a topic.
type OCIMessageSpec struct {
	Title string
	Body  string
	Type  string
}

// OCIMessage is a published message as it was delivered.
type OCIMessage struct {
	ID        string
	TopicID   string
	Title     string
	Body      string
	Type      string
	Timestamp string
}

// OCINotifications is OCI Notifications where the portable driver cannot express it:
// the state of a topic, the confirmation of a subscription, and writes that
// check an if-match.
type OCINotifications interface {
	OCITopics
	TopicDetails(id string) (OCITopicDetails, bool)
	UpdateTopicAttributes(
		ctx context.Context, id string, description *string, tags map[string]string, definedTags map[string]map[string]string, ifMatch string,
	) (*TopicInfo, error)
	DeleteTopicIfMatch(ctx context.Context, id, ifMatch string) (*TopicInfo, error)
	CreateSubscription(ctx context.Context, spec OCISubscriptionSpec) (*OCISubscription, error)
	GetSubscription(ctx context.Context, id string) (*OCISubscription, error)
	ListOCISubscriptions(ctx context.Context, compartmentID, topicID string) ([]OCISubscription, error)
	UpdateSubscription(ctx context.Context, id string, patch OCISubscriptionPatch) (*OCISubscription, error)
	ConfirmSubscription(ctx context.Context, id, token, protocol string) (*OCIConfirmationResult, error)
	UnsubscribeByToken(ctx context.Context, id, token, protocol string) error
	ResendSubscriptionConfirmation(ctx context.Context, id string) (*OCISubscription, error)
	ChangeSubscriptionCompartment(ctx context.Context, id, compartmentID, ifMatch string) error
	DeleteSubscription(ctx context.Context, id, ifMatch string) error
	PublishMessage(ctx context.Context, topicID string, spec OCIMessageSpec) (*OCIMessage, error)
}
