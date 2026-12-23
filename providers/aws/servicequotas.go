package aws

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/quota"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	cloudtraildriver "github.com/stackshy/cloudemu/v2/services/cloudtrail/driver"
)

// Identity of the service event AWS records when the status of a quota increase
// request changes. See "Logging Service Quotas API calls using AWS CloudTrail"
// in the Service Quotas user guide.
const (
	quotaEventSource     = "aws.servicequotas"
	quotaServiceHost     = "servicequotas.amazonaws.com"
	quotaStatusEventName = "UpdateServiceQuotaIncreaseRequestStatus"

	// serviceEventDetailType is the EventBridge detail-type of a CloudTrail record
	// a service wrote itself, rather than one for an API call.
	serviceEventDetailType = "AWS Service Event via CloudTrail"

	quotaEventTimeFormat = "2006-01-02T15:04:05.000Z"
)

// newServiceQuotas builds the Service Quotas registry. A requested increase is
// approved at once, or after a short PENDING window under AsyncSettle.
func newServiceQuotas(o *config.Options) *quota.Registry {
	r := quota.NewAWSDefaults(o.Clock)
	r.SetReviewDelay(o.SettleDuration(settle.DefaultQuotaReviewSettle))

	return r
}

// publishQuotaRequestStatus records the status change of a quota increase
// request in the CloudTrail event history and, as on AWS, puts it on the default
// EventBridge bus when a trail is logging.
//
//nolint:gocritic // the signature is quota.Registry.OnStatusChange's callback.
func (p *Provider) publishQuotaRequestStatus(ctx context.Context, cr quota.ChangeRequest) {
	record := p.quotaStatusRecord(&cr)

	body, err := json.Marshal(record)
	if err != nil {
		return
	}

	p.CloudTrail.RecordEvent(&cloudtraildriver.Event{
		EventID:         record.EventID,
		EventName:       quotaStatusEventName,
		EventSource:     quotaServiceHost,
		ReadOnly:        strconv.FormatBool(false),
		CloudTrailEvent: string(body),
	})

	if p.trailLogging(ctx) {
		p.EventBridge.PublishServiceEvent(ctx, quotaEventSource, serviceEventDetailType, record, nil)
	}
}

// trailLogging reports whether a trail in this Region is logging. CloudTrail
// only sends its records to EventBridge while one is.
func (p *Provider) trailLogging(ctx context.Context) bool {
	trails, err := p.CloudTrail.DescribeTrails(ctx, nil)
	if err != nil {
		return false
	}

	for i := range trails {
		status, err := p.CloudTrail.GetTrailStatus(ctx, trails[i].Name)
		if err == nil && status.IsLogging {
			return true
		}
	}

	return false
}

// quotaStatusRecord is the CloudTrail record of a request status change.
type quotaStatusRecord struct {
	EventVersion        string              `json:"eventVersion"`
	UserIdentity        quotaEventIdentity  `json:"userIdentity"`
	EventTime           string              `json:"eventTime"`
	EventSource         string              `json:"eventSource"`
	EventName           string              `json:"eventName"`
	AwsRegion           string              `json:"awsRegion"`
	SourceIPAddress     string              `json:"sourceIPAddress"`
	UserAgent           string              `json:"userAgent"`
	RequestParameters   any                 `json:"requestParameters"`
	ResponseElements    any                 `json:"responseElements"`
	EventID             string              `json:"eventID"`
	ReadOnly            bool                `json:"readOnly"`
	EventType           string              `json:"eventType"`
	ManagementEvent     bool                `json:"managementEvent"`
	RecipientAccountID  string              `json:"recipientAccountId"`
	ServiceEventDetails quotaServiceDetails `json:"serviceEventDetails"`
	EventCategory       string              `json:"eventCategory"`
}

type quotaEventIdentity struct {
	AccountID string `json:"accountId"`
	InvokedBy string `json:"invokedBy"`
}

type quotaServiceDetails struct {
	RequestID     string `json:"requestId"`
	NewStatus     string `json:"newStatus"`
	CreateTime    string `json:"createTime"`
	NewQuotaValue string `json:"newQuotaValue"`
	ServiceName   string `json:"serviceName"`
	QuotaName     string `json:"quotaName"`
	Unit          string `json:"unit"`
}

func (p *Provider) quotaStatusRecord(cr *quota.ChangeRequest) *quotaStatusRecord {
	return &quotaStatusRecord{
		EventVersion:       "1.08",
		UserIdentity:       quotaEventIdentity{AccountID: p.AccountID, InvokedBy: quotaServiceHost},
		EventTime:          cr.LastUpdated.Format(time.RFC3339),
		EventSource:        quotaServiceHost,
		EventName:          quotaStatusEventName,
		AwsRegion:          p.Region,
		SourceIPAddress:    quotaServiceHost,
		UserAgent:          quotaServiceHost,
		EventID:            idgen.UUID(),
		EventType:          "AwsServiceEvent",
		ManagementEvent:    true,
		RecipientAccountID: p.AccountID,
		ServiceEventDetails: quotaServiceDetails{
			RequestID:     cr.ID,
			NewStatus:     cr.Status,
			CreateTime:    cr.Created.Format(quotaEventTimeFormat),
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
