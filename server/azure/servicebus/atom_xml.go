package servicebus

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

const (
	sbCountNS             = "http://schemas.microsoft.com/netservices/2011/06/servicebus"
	xmlSchemaInstanceNS   = "http://www.w3.org/2001/XMLSchema-instance"
	atomEntryContentType  = "application/atom+xml;type=entry;charset=utf-8"
	atomFeedContentType   = "application/atom+xml;type=feed;charset=utf-8"
	atomContentTypeXML    = "application/xml"
	atomFilterCorrelation = "CorrelationFilter"
	atomFilterSQL         = "SqlFilter"
	atomFilterTrue        = "TrueFilter"
	atomFilterFalse       = "FalseFilter"
	atomExprTrue          = "1=1"
	atomExprFalse         = "1=0"
	atomZeroTime          = "0001-01-01T00:00:00"
	xmlSchemaNS           = "http://www.w3.org/2001/XMLSchema"
	atomMaxBodyBytes      = 1 << 20
)

var errUnsupportedEntityDescription = errors.New("unsupported entity description")

type atomFeed struct {
	XMLName xml.Name    `xml:"http://www.w3.org/2005/Atom feed"`
	Title   atomText    `xml:"title"`
	ID      string      `xml:"id"`
	Updated string      `xml:"updated"`
	Link    atomLink    `xml:"link"`
	Entries []atomEntry `xml:"entry"`
}

type atomEntry struct {
	XMLName   xml.Name    `xml:"http://www.w3.org/2005/Atom entry"`
	ID        string      `xml:"id,omitempty"`
	Title     atomText    `xml:"title"`
	Published string      `xml:"published,omitempty"`
	Updated   string      `xml:"updated,omitempty"`
	Link      *atomLink   `xml:"link,omitempty"`
	Content   atomContent `xml:"content"`
}

type atomText struct {
	Type string `xml:"type,attr,omitempty"`
	Text string `xml:",chardata"`
}

type atomLink struct {
	Rel  string `xml:"rel,attr"`
	Href string `xml:"href,attr"`
}

type atomContent struct {
	Type string `xml:"type,attr"`
	Body any    `xml:",any"`
}

type atomCountDetails struct {
	XMLNS                      string `xml:"xmlns:d2p1,attr"`
	ActiveMessageCount         int64  `xml:"d2p1:ActiveMessageCount"`
	DeadLetterMessageCount     int64  `xml:"d2p1:DeadLetterMessageCount"`
	ScheduledMessageCount      int64  `xml:"d2p1:ScheduledMessageCount"`
	TransferMessageCount       int64  `xml:"d2p1:TransferMessageCount"`
	TransferDeadLetterMsgCount int64  `xml:"d2p1:TransferDeadLetterMessageCount"`
}

type atomNamespaceInfo struct {
	XMLName       xml.Name `xml:"http://schemas.microsoft.com/netservices/2010/10/servicebus/connect NamespaceInfo"`
	Name          string   `xml:"Name"`
	NamespaceType string   `xml:"NamespaceType"`
	CreatedTime   string   `xml:"CreatedTime,omitempty"`
	ModifiedTime  string   `xml:"ModifiedTime,omitempty"`
	MessagingSKU  string   `xml:"MessagingSku,omitempty"`
}

type atomQueueDescription struct {
	XMLName xml.Name `xml:"http://schemas.microsoft.com/netservices/2010/10/servicebus/connect QueueDescription"`

	LockDuration       string            `xml:"LockDuration,omitempty"`
	MaxSizeInMegabytes int32             `xml:"MaxSizeInMegabytes,omitempty"`
	RequiresDupDetect  bool              `xml:"RequiresDuplicateDetection"`
	RequiresSession    bool              `xml:"RequiresSession"`
	DefaultMsgTTL      string            `xml:"DefaultMessageTimeToLive,omitempty"`
	DLQOnExpiration    bool              `xml:"DeadLetteringOnMessageExpiration"`
	DupDetectWindow    string            `xml:"DuplicateDetectionHistoryTimeWindow,omitempty"`
	MaxDeliveryCount   int32             `xml:"MaxDeliveryCount,omitempty"`
	EnableBatchedOps   *bool             `xml:"EnableBatchedOperations,omitempty"`
	Status             string            `xml:"Status,omitempty"`
	ForwardTo          string            `xml:"ForwardTo,omitempty"`
	ForwardDLQTo       string            `xml:"ForwardDeadLetteredMessagesTo,omitempty"`
	AutoDeleteOnIdle   string            `xml:"AutoDeleteOnIdle,omitempty"`
	EnablePartitioning bool              `xml:"EnablePartitioning"`
	EnableExpress      bool              `xml:"EnableExpress"`
	MaxMsgSizeKB       int64             `xml:"MaxMessageSizeInKilobytes,omitempty"`
	MessageCount       int64             `xml:"MessageCount"`
	CreatedAt          string            `xml:"CreatedAt,omitempty"`
	UpdatedAt          string            `xml:"UpdatedAt,omitempty"`
	AccessedAt         string            `xml:"AccessedAt,omitempty"`
	CountDetails       *atomCountDetails `xml:"CountDetails,omitempty"`
}

type atomTopicDescription struct {
	XMLName xml.Name `xml:"http://schemas.microsoft.com/netservices/2010/10/servicebus/connect TopicDescription"`

	DefaultMsgTTL      string            `xml:"DefaultMessageTimeToLive,omitempty"`
	MaxSizeInMegabytes int32             `xml:"MaxSizeInMegabytes,omitempty"`
	RequiresDupDetect  bool              `xml:"RequiresDuplicateDetection"`
	DupDetectWindow    string            `xml:"DuplicateDetectionHistoryTimeWindow,omitempty"`
	EnableBatchedOps   *bool             `xml:"EnableBatchedOperations,omitempty"`
	Status             string            `xml:"Status,omitempty"`
	SupportOrdering    bool              `xml:"SupportOrdering"`
	AutoDeleteOnIdle   string            `xml:"AutoDeleteOnIdle,omitempty"`
	EnablePartitioning bool              `xml:"EnablePartitioning"`
	EnableExpress      bool              `xml:"EnableExpress"`
	MaxMsgSizeKB       int64             `xml:"MaxMessageSizeInKilobytes,omitempty"`
	SubscriptionCount  int               `xml:"SubscriptionCount"`
	CreatedAt          string            `xml:"CreatedAt,omitempty"`
	UpdatedAt          string            `xml:"UpdatedAt,omitempty"`
	AccessedAt         string            `xml:"AccessedAt,omitempty"`
	CountDetails       *atomCountDetails `xml:"CountDetails,omitempty"`
}

type atomSubscriptionDescription struct {
	XMLName xml.Name `xml:"http://schemas.microsoft.com/netservices/2010/10/servicebus/connect SubscriptionDescription"`

	LockDuration          string            `xml:"LockDuration,omitempty"`
	RequiresSession       bool              `xml:"RequiresSession"`
	DefaultMsgTTL         string            `xml:"DefaultMessageTimeToLive,omitempty"`
	DLQOnExpiration       bool              `xml:"DeadLetteringOnMessageExpiration"`
	DLQOnFilterExceptions *bool             `xml:"DeadLetteringOnFilterEvaluationExceptions,omitempty"`
	MaxDeliveryCount      int32             `xml:"MaxDeliveryCount,omitempty"`
	EnableBatchedOps      *bool             `xml:"EnableBatchedOperations,omitempty"`
	Status                string            `xml:"Status,omitempty"`
	ForwardTo             string            `xml:"ForwardTo,omitempty"`
	ForwardDLQTo          string            `xml:"ForwardDeadLetteredMessagesTo,omitempty"`
	AutoDeleteOnIdle      string            `xml:"AutoDeleteOnIdle,omitempty"`
	MessageCount          int64             `xml:"MessageCount"`
	CreatedAt             string            `xml:"CreatedAt,omitempty"`
	UpdatedAt             string            `xml:"UpdatedAt,omitempty"`
	AccessedAt            string            `xml:"AccessedAt,omitempty"`
	CountDetails          *atomCountDetails `xml:"CountDetails,omitempty"`
}

type atomRuleDescription struct {
	XMLName xml.Name        `xml:"http://schemas.microsoft.com/netservices/2010/10/servicebus/connect RuleDescription"`
	Filter  *atomRuleFilter `xml:"Filter,omitempty"`
	Action  *atomRuleAction `xml:"Action,omitempty"`
	Name    string          `xml:"Name,omitempty"`
}

type atomRuleDescriptionIn struct {
	XMLName xml.Name          `xml:"http://schemas.microsoft.com/netservices/2010/10/servicebus/connect RuleDescription"`
	Filter  *atomRuleFilterIn `xml:"Filter,omitempty"`
	Action  *atomRuleAction   `xml:"Action,omitempty"`
	Name    string            `xml:"Name,omitempty"`
}

type atomRuleFilterIn struct {
	NSIType            string           `xml:"http://www.w3.org/2001/XMLSchema-instance type,attr"`
	PlainType          string           `xml:"type,attr"`
	SQLExpression      string           `xml:"SqlExpression"`
	CompatibilityLevel int              `xml:"CompatibilityLevel"`
	RequiresPreprocess bool             `xml:"RequiresPreprocessing"`
	CorrelationID      string           `xml:"CorrelationId"`
	MessageID          string           `xml:"MessageId"`
	To                 string           `xml:"To"`
	ReplyTo            string           `xml:"ReplyTo"`
	Label              string           `xml:"Label"`
	SessionID          string           `xml:"SessionId"`
	ReplyToSessionID   string           `xml:"ReplyToSessionId"`
	ContentType        string           `xml:"ContentType"`
	Properties         *atomRulePropsIn `xml:"Properties"`
}

func (f *atomRuleFilterIn) filterType() string {
	if f.NSIType != "" {
		return f.NSIType
	}

	return f.PlainType
}

type atomRulePropsIn struct {
	Items []atomKeyValuePairIn `xml:"KeyValueOfstringanyType"`
}

type atomKeyValuePairIn struct {
	Key   string `xml:"Key"`
	Value string `xml:"Value"`
}

type atomRuleFilter struct {
	XMLNSInstance      string              `xml:"xmlns:i,attr,omitempty"`
	Type               string              `xml:"i:type,attr,omitempty"`
	SQLExpression      string              `xml:"SqlExpression,omitempty"`
	CompatibilityLevel int                 `xml:"CompatibilityLevel,omitempty"`
	RequiresPreprocess bool                `xml:"RequiresPreprocessing,omitempty"`
	CorrelationID      string              `xml:"CorrelationId,omitempty"`
	MessageID          string              `xml:"MessageId,omitempty"`
	To                 string              `xml:"To,omitempty"`
	ReplyTo            string              `xml:"ReplyTo,omitempty"`
	Label              string              `xml:"Label,omitempty"`
	SessionID          string              `xml:"SessionId,omitempty"`
	ReplyToSessionID   string              `xml:"ReplyToSessionId,omitempty"`
	ContentType        string              `xml:"ContentType,omitempty"`
	Properties         *atomRuleProperties `xml:"Properties,omitempty"`
}

type atomRuleProperties struct {
	Items []atomKeyValuePair `xml:"KeyValueOfstringanyType"`
}

type atomKeyValuePair struct {
	Key   string          `xml:"Key"`
	Value atomTypedString `xml:"Value"`
}

type atomTypedString struct {
	XMLNSInstance string `xml:"xmlns:i,attr"`
	XMLNSSchema   string `xml:"xmlns:d2p1,attr"`
	Type          string `xml:"i:type,attr"`
	Text          string `xml:",chardata"`
}

type atomRuleAction struct {
	XMLNSInstance      string `xml:"xmlns:i,attr,omitempty"`
	Type               string `xml:"i:type,attr,omitempty"`
	SQLExpression      string `xml:"SqlExpression,omitempty"`
	CompatibilityLevel int    `xml:"CompatibilityLevel,omitempty"`
}

type rawAtomEntry struct {
	Content struct {
		Inner []byte `xml:",innerxml"`
	} `xml:"content"`
}

type decodedEntity struct {
	kind  string
	queue *mqdriver.AzureQueueSettings
	topic *mqdriver.AzureTopicSettings
}

func readAtomEntity(r *http.Request) (*decodedEntity, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, atomMaxBodyBytes))
	if err != nil {
		return nil, err
	}

	var entry rawAtomEntry
	if err := xml.Unmarshal(body, &entry); err != nil {
		return nil, err
	}

	return (atomDecoder{}).decodeEntity(entry.Content.Inner)
}

type atomDecoder struct{}

func (atomDecoder) decodeEntity(inner []byte) (*decodedEntity, error) {
	dec := xml.NewDecoder(strings.NewReader(string(inner)))

	for {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}

		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}

		switch se.Name.Local {
		case "QueueDescription":
			var d atomQueueDescription
			if err := dec.DecodeElement(&d, &se); err != nil {
				return nil, err
			}

			return &decodedEntity{kind: atomKindQueue, queue: queueSettingsFromAtom(&d)}, nil
		case "TopicDescription":
			var d atomTopicDescription
			if err := dec.DecodeElement(&d, &se); err != nil {
				return nil, err
			}

			return &decodedEntity{kind: atomKindTopic, topic: topicSettingsFromAtom(&d)}, nil
		default:
			return nil, fmt.Errorf("%w: %s", errUnsupportedEntityDescription, se.Name.Local)
		}
	}
}

func readAtomSubscription(r *http.Request) (*mqdriver.AzureSubscriptionSettings, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, atomMaxBodyBytes))
	if err != nil {
		return nil, err
	}

	var entry rawAtomEntry
	if err := xml.Unmarshal(body, &entry); err != nil {
		return nil, err
	}

	var d atomSubscriptionDescription
	if err := xml.Unmarshal(entry.Content.Inner, &d); err != nil {
		return nil, err
	}

	return subSettingsFromAtom(&d), nil
}

func readAtomRule(r *http.Request) (*mqdriver.AzureRuleSettings, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, atomMaxBodyBytes))
	if err != nil {
		return nil, err
	}

	var entry rawAtomEntry
	if err := xml.Unmarshal(body, &entry); err != nil {
		return nil, err
	}

	var d atomRuleDescriptionIn
	if err := xml.Unmarshal(entry.Content.Inner, &d); err != nil {
		return nil, err
	}

	return ruleSettingsFromAtom(&d), nil
}

func queueSettingsFromAtom(d *atomQueueDescription) *mqdriver.AzureQueueSettings {
	return &mqdriver.AzureQueueSettings{
		Status:                              d.Status,
		MaxSizeInMegabytes:                  d.MaxSizeInMegabytes,
		MaxDeliveryCount:                    d.MaxDeliveryCount,
		MaxMessageSizeInKilobytes:           d.MaxMsgSizeKB,
		LockDuration:                        d.LockDuration,
		DefaultMessageTimeToLive:            d.DefaultMsgTTL,
		AutoDeleteOnIdle:                    d.AutoDeleteOnIdle,
		DuplicateDetectionHistoryTimeWindow: d.DupDetectWindow,
		ForwardTo:                           d.ForwardTo,
		ForwardDeadLetteredTo:               d.ForwardDLQTo,
		RequiresDuplicateDetection:          d.RequiresDupDetect,
		RequiresSession:                     d.RequiresSession,
		DeadLetteringOnExpiration:           d.DLQOnExpiration,
		EnablePartitioning:                  d.EnablePartitioning,
		EnableExpress:                       d.EnableExpress,
		EnableBatchedOperations:             d.EnableBatchedOps,
	}
}

func topicSettingsFromAtom(d *atomTopicDescription) *mqdriver.AzureTopicSettings {
	return &mqdriver.AzureTopicSettings{
		Status:                              d.Status,
		MaxMessageSizeInKilobytes:           d.MaxMsgSizeKB,
		MaxSizeInMegabytes:                  d.MaxSizeInMegabytes,
		DefaultMessageTimeToLive:            d.DefaultMsgTTL,
		AutoDeleteOnIdle:                    d.AutoDeleteOnIdle,
		DuplicateDetectionHistoryTimeWindow: d.DupDetectWindow,
		RequiresDuplicateDetection:          d.RequiresDupDetect,
		EnablePartitioning:                  d.EnablePartitioning,
		EnableExpress:                       d.EnableExpress,
		EnableBatchedOperations:             d.EnableBatchedOps,
		SupportOrdering:                     d.SupportOrdering,
	}
}

func subSettingsFromAtom(d *atomSubscriptionDescription) *mqdriver.AzureSubscriptionSettings {
	return &mqdriver.AzureSubscriptionSettings{
		Status:                     d.Status,
		MaxDeliveryCount:           d.MaxDeliveryCount,
		LockDuration:               d.LockDuration,
		DefaultMessageTimeToLive:   d.DefaultMsgTTL,
		AutoDeleteOnIdle:           d.AutoDeleteOnIdle,
		RequiresSession:            d.RequiresSession,
		DeadLetteringOnExpiration:  d.DLQOnExpiration,
		DeadLetteringOnFilterError: d.DLQOnFilterExceptions,
		EnableBatchedOperations:    d.EnableBatchedOps,
		ForwardTo:                  d.ForwardTo,
		ForwardDeadLetteredTo:      d.ForwardDLQTo,
	}
}

func ruleSettingsFromAtom(d *atomRuleDescriptionIn) *mqdriver.AzureRuleSettings {
	out := &mqdriver.AzureRuleSettings{}

	if d.Action != nil && d.Action.SQLExpression != "" {
		out.Action = &mqdriver.AzureSQLExpression{
			Expression:         d.Action.SQLExpression,
			CompatibilityLevel: d.Action.CompatibilityLevel,
		}
	}

	if d.Filter == nil {
		return out
	}

	switch ft := d.Filter.filterType(); {
	case strings.EqualFold(ft, atomFilterCorrelation):
		out.FilterType = atomFilterCorrelation
		out.CorrelationFilter = correlationFromAtom(d.Filter)
	case strings.EqualFold(ft, atomFilterTrue):
		out.FilterType = atomFilterSQL
		out.SQLFilter = &mqdriver.AzureSQLExpression{Expression: atomExprTrue}
	case strings.EqualFold(ft, atomFilterFalse):
		out.FilterType = atomFilterSQL
		out.SQLFilter = &mqdriver.AzureSQLExpression{Expression: atomExprFalse}
	default:
		out.FilterType = atomFilterSQL
		out.SQLFilter = &mqdriver.AzureSQLExpression{
			Expression:         d.Filter.SQLExpression,
			CompatibilityLevel: d.Filter.CompatibilityLevel,
			RequiresPreprocess: d.Filter.RequiresPreprocess,
		}
	}

	return out
}

func correlationFromAtom(f *atomRuleFilterIn) *mqdriver.AzureCorrelationFilter {
	cf := &mqdriver.AzureCorrelationFilter{
		CorrelationID:    f.CorrelationID,
		MessageID:        f.MessageID,
		To:               f.To,
		ReplyTo:          f.ReplyTo,
		Label:            f.Label,
		SessionID:        f.SessionID,
		ReplyToSessionID: f.ReplyToSessionID,
		ContentType:      f.ContentType,
	}

	if f.Properties != nil && len(f.Properties.Items) > 0 {
		cf.Properties = make(map[string]string, len(f.Properties.Items))
		for _, kv := range f.Properties.Items {
			cf.Properties[kv.Key] = kv.Value
		}
	}

	return cf
}

func queueAtomEntry(baseURL string, q *mqdriver.AzureQueue) atomEntry {
	id := baseURL + "/" + q.Name
	total := q.Counts.Active + q.Counts.DeadLetter + q.Counts.Scheduled
	s := q.Settings

	return atomEntry{
		ID:        id,
		Title:     atomText{Type: atomTextType, Text: q.Name},
		Published: formatAtomTime(q.CreatedAt),
		Updated:   formatAtomTime(q.UpdatedAt),
		Link:      &atomLink{Rel: atomRelSelf, Href: id},
		Content: atomContent{
			Type: atomContentTypeXML,
			Body: atomQueueDescription{
				LockDuration:       s.LockDuration,
				MaxSizeInMegabytes: s.MaxSizeInMegabytes,
				RequiresDupDetect:  s.RequiresDuplicateDetection,
				RequiresSession:    s.RequiresSession,
				DefaultMsgTTL:      s.DefaultMessageTimeToLive,
				DLQOnExpiration:    s.DeadLetteringOnExpiration,
				DupDetectWindow:    s.DuplicateDetectionHistoryTimeWindow,
				MaxDeliveryCount:   s.MaxDeliveryCount,
				EnableBatchedOps:   s.EnableBatchedOperations,
				Status:             s.Status,
				ForwardTo:          s.ForwardTo,
				ForwardDLQTo:       s.ForwardDeadLetteredTo,
				AutoDeleteOnIdle:   s.AutoDeleteOnIdle,
				EnablePartitioning: s.EnablePartitioning,
				EnableExpress:      s.EnableExpress,
				MaxMsgSizeKB:       s.MaxMessageSizeInKilobytes,
				MessageCount:       total,
				CreatedAt:          formatAtomDescTime(q.CreatedAt),
				UpdatedAt:          formatAtomDescTime(q.UpdatedAt),
				AccessedAt:         formatAtomDescTime(q.UpdatedAt),
				CountDetails: &atomCountDetails{
					XMLNS:                  sbCountNS,
					ActiveMessageCount:     q.Counts.Active,
					DeadLetterMessageCount: q.Counts.DeadLetter,
					ScheduledMessageCount:  q.Counts.Scheduled,
				},
			},
		},
	}
}

func topicAtomEntry(baseURL string, t *mqdriver.AzureTopic) atomEntry {
	id := baseURL + "/" + t.Name
	s := t.Settings

	return atomEntry{
		ID:        id,
		Title:     atomText{Type: atomTextType, Text: t.Name},
		Published: formatAtomTime(t.CreatedAt),
		Updated:   formatAtomTime(t.UpdatedAt),
		Link:      &atomLink{Rel: atomRelSelf, Href: id},
		Content: atomContent{
			Type: atomContentTypeXML,
			Body: atomTopicDescription{
				DefaultMsgTTL:      s.DefaultMessageTimeToLive,
				MaxSizeInMegabytes: s.MaxSizeInMegabytes,
				RequiresDupDetect:  s.RequiresDuplicateDetection,
				DupDetectWindow:    s.DuplicateDetectionHistoryTimeWindow,
				EnableBatchedOps:   s.EnableBatchedOperations,
				Status:             s.Status,
				SupportOrdering:    s.SupportOrdering,
				AutoDeleteOnIdle:   s.AutoDeleteOnIdle,
				EnablePartitioning: s.EnablePartitioning,
				EnableExpress:      s.EnableExpress,
				MaxMsgSizeKB:       s.MaxMessageSizeInKilobytes,
				SubscriptionCount:  t.SubscriptionCount,
				CreatedAt:          formatAtomDescTime(t.CreatedAt),
				UpdatedAt:          formatAtomDescTime(t.UpdatedAt),
				AccessedAt:         formatAtomDescTime(t.UpdatedAt),
				CountDetails:       &atomCountDetails{XMLNS: sbCountNS},
			},
		},
	}
}

func subscriptionAtomEntry(baseURL, topic string, sub *mqdriver.AzureSubscription) atomEntry {
	id := baseURL + "/" + topic + "/Subscriptions/" + sub.Name
	total := sub.Counts.Active + sub.Counts.DeadLetter + sub.Counts.Scheduled
	s := sub.Settings

	return atomEntry{
		ID:        id,
		Title:     atomText{Type: atomTextType, Text: sub.Name},
		Published: formatAtomTime(sub.CreatedAt),
		Updated:   formatAtomTime(sub.UpdatedAt),
		Link:      &atomLink{Rel: atomRelSelf, Href: id},
		Content: atomContent{
			Type: atomContentTypeXML,
			Body: atomSubscriptionDescription{
				LockDuration:          s.LockDuration,
				RequiresSession:       s.RequiresSession,
				DefaultMsgTTL:         s.DefaultMessageTimeToLive,
				DLQOnExpiration:       s.DeadLetteringOnExpiration,
				DLQOnFilterExceptions: s.DeadLetteringOnFilterError,
				MaxDeliveryCount:      s.MaxDeliveryCount,
				EnableBatchedOps:      s.EnableBatchedOperations,
				Status:                s.Status,
				ForwardTo:             s.ForwardTo,
				ForwardDLQTo:          s.ForwardDeadLetteredTo,
				AutoDeleteOnIdle:      s.AutoDeleteOnIdle,
				MessageCount:          total,
				CreatedAt:             formatAtomDescTime(sub.CreatedAt),
				UpdatedAt:             formatAtomDescTime(sub.UpdatedAt),
				AccessedAt:            formatAtomDescTime(sub.UpdatedAt),
				CountDetails: &atomCountDetails{
					XMLNS:                  sbCountNS,
					ActiveMessageCount:     sub.Counts.Active,
					DeadLetterMessageCount: sub.Counts.DeadLetter,
					ScheduledMessageCount:  sub.Counts.Scheduled,
				},
			},
		},
	}
}

func ruleAtomEntry(baseURL, topic, sub string, rule *mqdriver.AzureRule) atomEntry {
	id := baseURL + "/" + topic + "/Subscriptions/" + sub + "/Rules/" + rule.Name
	body := atomRuleDescription{Name: rule.Name}

	if rule.Settings.FilterType == atomFilterCorrelation && rule.Settings.CorrelationFilter != nil {
		cf := rule.Settings.CorrelationFilter
		body.Filter = &atomRuleFilter{
			XMLNSInstance:    xmlSchemaInstanceNS,
			Type:             atomFilterCorrelation,
			CorrelationID:    cf.CorrelationID,
			MessageID:        cf.MessageID,
			To:               cf.To,
			ReplyTo:          cf.ReplyTo,
			Label:            cf.Label,
			SessionID:        cf.SessionID,
			ReplyToSessionID: cf.ReplyToSessionID,
			ContentType:      cf.ContentType,
			Properties:       atomRulePropsFromMap(cf.Properties),
		}
	} else if rule.Settings.SQLFilter != nil {
		filterType := atomFilterSQL

		switch rule.Settings.SQLFilter.Expression {
		case atomExprTrue:
			filterType = atomFilterTrue
		case atomExprFalse:
			filterType = atomFilterFalse
		}

		body.Filter = &atomRuleFilter{
			XMLNSInstance:      xmlSchemaInstanceNS,
			Type:               filterType,
			SQLExpression:      rule.Settings.SQLFilter.Expression,
			CompatibilityLevel: rule.Settings.SQLFilter.CompatibilityLevel,
			RequiresPreprocess: rule.Settings.SQLFilter.RequiresPreprocess,
		}
	}

	if rule.Settings.Action != nil && rule.Settings.Action.Expression != "" {
		body.Action = &atomRuleAction{
			XMLNSInstance:      xmlSchemaInstanceNS,
			Type:               "SqlRuleAction",
			SQLExpression:      rule.Settings.Action.Expression,
			CompatibilityLevel: rule.Settings.Action.CompatibilityLevel,
		}
	} else {
		body.Action = &atomRuleAction{
			XMLNSInstance: xmlSchemaInstanceNS,
			Type:          "EmptyRuleAction",
		}
	}

	return atomEntry{
		ID:      id,
		Title:   atomText{Type: atomTextType, Text: rule.Name},
		Link:    &atomLink{Rel: atomRelSelf, Href: id},
		Content: atomContent{Type: atomContentTypeXML, Body: body},
	}
}

func atomRulePropsFromMap(m map[string]string) *atomRuleProperties {
	if len(m) == 0 {
		return nil
	}

	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	items := make([]atomKeyValuePair, 0, len(keys))
	for _, k := range keys {
		items = append(items, atomKeyValuePair{
			Key: k,
			Value: atomTypedString{
				XMLNSInstance: xmlSchemaInstanceNS,
				XMLNSSchema:   xmlSchemaNS,
				Type:          "d2p1:string",
				Text:          m[k],
			},
		})
	}

	return &atomRuleProperties{Items: items}
}

func formatAtomTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}

	return t.UTC().Format(time.RFC3339)
}

func formatAtomDescTime(t time.Time) string {
	if t.IsZero() {
		return atomZeroTime
	}

	return t.UTC().Format(time.RFC3339)
}

func writeAtomXML(w http.ResponseWriter, status int, contentType string, v any) {
	data, err := xml.Marshal(v)
	if err != nil {
		writeDataPlaneError(w, http.StatusInternalServerError, err.Error())
		return
	}

	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(status)
	_, _ = w.Write([]byte(xml.Header))
	_, _ = w.Write(data) //nolint:gosec // XML-encoded Atom response with application/atom+xml Content-Type
}
