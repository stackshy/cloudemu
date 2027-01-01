package servicequotas

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/awsevents"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	cloudtraildriver "github.com/stackshy/cloudemu/v2/services/cloudtrail/driver"
	"github.com/stackshy/cloudemu/v2/services/servicequotas/driver"
)

// Identity of the service event AWS records when the status of a quota increase
// request changes. See "Logging Service Quotas API calls using AWS CloudTrail"
// in the Service Quotas user guide.
const (
	eventSource     = "aws.servicequotas"
	serviceHost     = "servicequotas.amazonaws.com"
	statusEventName = "UpdateServiceQuotaIncreaseRequestStatus"

	// serviceEventDetailType is the EventBridge detail-type of a CloudTrail record
	// a service wrote itself, rather than one for an API call.
	serviceEventDetailType = "AWS Service Event via CloudTrail"

	eventTimeFormat = "2006-01-02T15:04:05.000Z"
)

// Trail is the CloudTrail of the region: its event history and its trails.
type Trail interface {
	cloudtraildriver.EventRecorder
	DescribeTrails(ctx context.Context, nameList []string) ([]cloudtraildriver.Trail, error)
	GetTrailStatus(ctx context.Context, nameOrARN string) (*cloudtraildriver.TrailStatus, error)
}

// SetTrail wires the CloudTrail that records the status changes of increase
// requests. Without one they are not reported.
func (m *Mock) SetTrail(t Trail) { m.trail = t }

// SetEventPublisher wires the EventBridge default bus that gets the status
// changes while a trail is logging.
func (m *Mock) SetEventPublisher(p awsevents.Publisher) { m.publisher = p }

// report records the status changes of requests in the CloudTrail event history
// and, as on AWS, puts them on the default EventBridge bus when a trail is
// logging. The caller does not hold mu.
func (m *Mock) report(ctx context.Context, changed ...driver.ChangeRequest) {
	if m.trail == nil {
		return
	}

	for i := range changed {
		record := m.statusRecord(&changed[i])

		body, err := json.Marshal(record)
		if err != nil {
			continue
		}

		lifecycle.Defer(ctx, func(ctx context.Context) {
			m.trail.RecordEvent(&cloudtraildriver.Event{
				EventID:         record.EventID,
				EventName:       statusEventName,
				EventSource:     serviceHost,
				ReadOnly:        strconv.FormatBool(false),
				CloudTrailEvent: string(body),
			})

			if m.publisher != nil && m.trailLogging(ctx) {
				m.publisher.PublishServiceEvent(ctx, eventSource, serviceEventDetailType, record, nil)
			}
		})
	}
}

// trailLogging reports whether a trail in this Region is logging. CloudTrail
// only sends its records to EventBridge while one is.
func (m *Mock) trailLogging(ctx context.Context) bool {
	trails, err := m.trail.DescribeTrails(ctx, nil)
	if err != nil {
		return false
	}

	for i := range trails {
		status, err := m.trail.GetTrailStatus(ctx, trails[i].Name)
		if err == nil && status.IsLogging {
			return true
		}
	}

	return false
}

// statusRecord is the CloudTrail record of a request status change.
type statusRecord struct {
	EventVersion        string         `json:"eventVersion"`
	UserIdentity        eventIdentity  `json:"userIdentity"`
	EventTime           string         `json:"eventTime"`
	EventSource         string         `json:"eventSource"`
	EventName           string         `json:"eventName"`
	AwsRegion           string         `json:"awsRegion"`
	SourceIPAddress     string         `json:"sourceIPAddress"`
	UserAgent           string         `json:"userAgent"`
	RequestParameters   any            `json:"requestParameters"`
	ResponseElements    any            `json:"responseElements"`
	EventID             string         `json:"eventID"`
	ReadOnly            bool           `json:"readOnly"`
	EventType           string         `json:"eventType"`
	ManagementEvent     bool           `json:"managementEvent"`
	RecipientAccountID  string         `json:"recipientAccountId"`
	ServiceEventDetails serviceDetails `json:"serviceEventDetails"`
	EventCategory       string         `json:"eventCategory"`
}

type eventIdentity struct {
	AccountID string `json:"accountId"`
	InvokedBy string `json:"invokedBy"`
}

type serviceDetails struct {
	RequestID     string `json:"requestId"`
	NewStatus     string `json:"newStatus"`
	CreateTime    string `json:"createTime"`
	NewQuotaValue string `json:"newQuotaValue"`
	ServiceName   string `json:"serviceName"`
	QuotaName     string `json:"quotaName"`
	Unit          string `json:"unit"`
}

func (m *Mock) statusRecord(cr *driver.ChangeRequest) *statusRecord {
	return &statusRecord{
		EventVersion:       "1.08",
		UserIdentity:       eventIdentity{AccountID: m.opts.AccountID, InvokedBy: serviceHost},
		EventTime:          cr.LastUpdated.Format(time.RFC3339),
		EventSource:        serviceHost,
		EventName:          statusEventName,
		AwsRegion:          m.opts.Region,
		SourceIPAddress:    serviceHost,
		UserAgent:          serviceHost,
		EventID:            idgen.UUID(),
		EventType:          "AwsServiceEvent",
		ManagementEvent:    true,
		RecipientAccountID: m.opts.AccountID,
		ServiceEventDetails: serviceDetails{
			RequestID:     cr.ID,
			NewStatus:     string(cr.Status),
			CreateTime:    cr.Created.Format(eventTimeFormat),
			NewQuotaValue: decimal(cr.DesiredValue),
			ServiceName:   cr.ServiceName,
			QuotaName:     cr.QuotaName,
			Unit:          cr.Unit,
		},
		EventCategory: "Management",
	}
}

// decimal formats v with at least one decimal, the way the record does ("10.0").
func decimal(v float64) string {
	s := strconv.FormatFloat(v, 'f', -1, 64)
	if !strings.Contains(s, ".") {
		s += ".0"
	}

	return s
}
