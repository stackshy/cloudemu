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
	atomAuthRuleTypeSAS   = "SharedAccessAuthorizationRule"
	atomExprTrue          = "1=1"
	atomExprFalse         = "1=0"
	atomZeroTime          = "0001-01-01T00:00:00"
	xmlSchemaNS           = "http://www.w3.org/2001/XMLSchema"
	atomMaxBodyBytes      = 1 << 20
)

var (
	errUnsupportedEntityDescription = errors.New("unsupported entity description")
	errUnsupportedAtomFeature       = errors.New("unsupported Service Bus Atom feature")
	errUnexpectedAtomRoot           = errors.New("unexpected Atom root element")
	errMissingXMLElement            = errors.New("missing XML element")
	errMissingAtomContent           = errors.New("missing Atom content")
)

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
	MessagingSKU  string   `xml:"MessagingSKU,omitempty"`
}

type atomAuthorizationRule struct {
	XMLNSInstance string   `xml:"xmlns:i,attr"`
	Type          string   `xml:"i:type,attr"`
	ClaimType     string   `xml:"ClaimType"`
	ClaimValue    string   `xml:"ClaimValue"`
	Rights        []string `xml:"Rights>AccessRights"`
	CreatedTime   string   `xml:"CreatedTime,omitempty"`
	ModifiedTime  string   `xml:"ModifiedTime,omitempty"`
	KeyName       string   `xml:"KeyName"`
	PrimaryKey    string   `xml:"PrimaryKey"`
	SecondaryKey  string   `xml:"SecondaryKey"`
}

type atomAuthorizationRuleIn struct {
	NSIType      string   `xml:"http://www.w3.org/2001/XMLSchema-instance type,attr"`
	PlainType    string   `xml:"type,attr"`
	ClaimType    string   `xml:"ClaimType"`
	ClaimValue   string   `xml:"ClaimValue"`
	Rights       []string `xml:"Rights>AccessRights"`
	KeyName      string   `xml:"KeyName"`
	PrimaryKey   string   `xml:"PrimaryKey"`
	SecondaryKey string   `xml:"SecondaryKey"`
}

func (r *atomAuthorizationRuleIn) ruleType() string {
	if r.NSIType != "" {
		return r.NSIType
	}

	return r.PlainType
}

type atomQueueDescription struct {
	XMLName xml.Name `xml:"http://schemas.microsoft.com/netservices/2010/10/servicebus/connect QueueDescription"`

	LockDuration       string                  `xml:"LockDuration,omitempty"`
	MaxSizeInMegabytes int32                   `xml:"MaxSizeInMegabytes,omitempty"`
	RequiresDupDetect  bool                    `xml:"RequiresDuplicateDetection"`
	RequiresSession    bool                    `xml:"RequiresSession"`
	DefaultMsgTTL      string                  `xml:"DefaultMessageTimeToLive,omitempty"`
	DLQOnExpiration    bool                    `xml:"DeadLetteringOnMessageExpiration"`
	DupDetectWindow    string                  `xml:"DuplicateDetectionHistoryTimeWindow,omitempty"`
	MaxDeliveryCount   int32                   `xml:"MaxDeliveryCount,omitempty"`
	EnableBatchedOps   *bool                   `xml:"EnableBatchedOperations,omitempty"`
	AuthorizationRules []atomAuthorizationRule `xml:"AuthorizationRules>AuthorizationRule,omitempty"`
	Status             string                  `xml:"Status,omitempty"`
	ForwardTo          string                  `xml:"ForwardTo,omitempty"`
	ForwardDLQTo       string                  `xml:"ForwardDeadLetteredMessagesTo,omitempty"`
	UserMetadata       string                  `xml:"UserMetadata,omitempty"`
	AutoDeleteOnIdle   string                  `xml:"AutoDeleteOnIdle,omitempty"`
	EnablePartitioning bool                    `xml:"EnablePartitioning"`
	EnableExpress      bool                    `xml:"EnableExpress"`
	MaxMsgSizeKB       int64                   `xml:"MaxMessageSizeInKilobytes,omitempty"`
	MessageCount       int64                   `xml:"MessageCount"`
	CreatedAt          string                  `xml:"CreatedAt,omitempty"`
	UpdatedAt          string                  `xml:"UpdatedAt,omitempty"`
	AccessedAt         string                  `xml:"AccessedAt,omitempty"`
	CountDetails       *atomCountDetails       `xml:"CountDetails,omitempty"`
}

type atomQueueDescriptionIn struct {
	XMLName xml.Name `xml:"http://schemas.microsoft.com/netservices/2010/10/servicebus/connect QueueDescription"`

	LockDuration       string                    `xml:"LockDuration,omitempty"`
	MaxSizeInMegabytes int32                     `xml:"MaxSizeInMegabytes,omitempty"`
	RequiresDupDetect  bool                      `xml:"RequiresDuplicateDetection"`
	RequiresSession    bool                      `xml:"RequiresSession"`
	DefaultMsgTTL      string                    `xml:"DefaultMessageTimeToLive,omitempty"`
	DLQOnExpiration    bool                      `xml:"DeadLetteringOnMessageExpiration"`
	DupDetectWindow    string                    `xml:"DuplicateDetectionHistoryTimeWindow,omitempty"`
	MaxDeliveryCount   int32                     `xml:"MaxDeliveryCount,omitempty"`
	EnableBatchedOps   *bool                     `xml:"EnableBatchedOperations,omitempty"`
	AuthorizationRules []atomAuthorizationRuleIn `xml:"AuthorizationRules>AuthorizationRule"`
	Status             string                    `xml:"Status,omitempty"`
	ForwardTo          string                    `xml:"ForwardTo,omitempty"`
	ForwardDLQTo       string                    `xml:"ForwardDeadLetteredMessagesTo,omitempty"`
	UserMetadata       string                    `xml:"UserMetadata,omitempty"`
	AutoDeleteOnIdle   string                    `xml:"AutoDeleteOnIdle,omitempty"`
	EnablePartitioning bool                      `xml:"EnablePartitioning"`
	EnableExpress      bool                      `xml:"EnableExpress"`
	MaxMsgSizeKB       int64                     `xml:"MaxMessageSizeInKilobytes,omitempty"`
}

type atomTopicDescription struct {
	XMLName xml.Name `xml:"http://schemas.microsoft.com/netservices/2010/10/servicebus/connect TopicDescription"`

	DefaultMsgTTL      string                  `xml:"DefaultMessageTimeToLive,omitempty"`
	MaxSizeInMegabytes int32                   `xml:"MaxSizeInMegabytes,omitempty"`
	RequiresDupDetect  bool                    `xml:"RequiresDuplicateDetection"`
	DupDetectWindow    string                  `xml:"DuplicateDetectionHistoryTimeWindow,omitempty"`
	EnableBatchedOps   *bool                   `xml:"EnableBatchedOperations,omitempty"`
	AuthorizationRules []atomAuthorizationRule `xml:"AuthorizationRules>AuthorizationRule,omitempty"`
	Status             string                  `xml:"Status,omitempty"`
	SupportOrdering    bool                    `xml:"SupportOrdering"`
	UserMetadata       string                  `xml:"UserMetadata,omitempty"`
	AutoDeleteOnIdle   string                  `xml:"AutoDeleteOnIdle,omitempty"`
	EnablePartitioning bool                    `xml:"EnablePartitioning"`
	EnableExpress      bool                    `xml:"EnableExpress"`
	MaxMsgSizeKB       int64                   `xml:"MaxMessageSizeInKilobytes,omitempty"`
	SubscriptionCount  int                     `xml:"SubscriptionCount"`
	CreatedAt          string                  `xml:"CreatedAt,omitempty"`
	UpdatedAt          string                  `xml:"UpdatedAt,omitempty"`
	AccessedAt         string                  `xml:"AccessedAt,omitempty"`
	CountDetails       *atomCountDetails       `xml:"CountDetails,omitempty"`
}

type atomTopicDescriptionIn struct {
	XMLName xml.Name `xml:"http://schemas.microsoft.com/netservices/2010/10/servicebus/connect TopicDescription"`

	DefaultMsgTTL      string                    `xml:"DefaultMessageTimeToLive,omitempty"`
	MaxSizeInMegabytes int32                     `xml:"MaxSizeInMegabytes,omitempty"`
	RequiresDupDetect  bool                      `xml:"RequiresDuplicateDetection"`
	DupDetectWindow    string                    `xml:"DuplicateDetectionHistoryTimeWindow,omitempty"`
	EnableBatchedOps   *bool                     `xml:"EnableBatchedOperations,omitempty"`
	AuthorizationRules []atomAuthorizationRuleIn `xml:"AuthorizationRules>AuthorizationRule"`
	Status             string                    `xml:"Status,omitempty"`
	SupportOrdering    bool                      `xml:"SupportOrdering"`
	UserMetadata       string                    `xml:"UserMetadata,omitempty"`
	AutoDeleteOnIdle   string                    `xml:"AutoDeleteOnIdle,omitempty"`
	EnablePartitioning bool                      `xml:"EnablePartitioning"`
	EnableExpress      bool                      `xml:"EnableExpress"`
	MaxMsgSizeKB       int64                     `xml:"MaxMessageSizeInKilobytes,omitempty"`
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
	UserMetadata          string            `xml:"UserMetadata,omitempty"`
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

type atomSubscriptionDescriptionIn struct {
	XMLName xml.Name `xml:"http://schemas.microsoft.com/netservices/2010/10/servicebus/connect SubscriptionDescription"`

	LockDuration          string                 `xml:"LockDuration,omitempty"`
	RequiresSession       bool                   `xml:"RequiresSession"`
	DefaultMsgTTL         string                 `xml:"DefaultMessageTimeToLive,omitempty"`
	DLQOnExpiration       bool                   `xml:"DeadLetteringOnMessageExpiration"`
	DLQOnFilterExceptions *bool                  `xml:"DeadLetteringOnFilterEvaluationExceptions,omitempty"`
	MaxDeliveryCount      int32                  `xml:"MaxDeliveryCount,omitempty"`
	EnableBatchedOps      *bool                  `xml:"EnableBatchedOperations,omitempty"`
	Status                string                 `xml:"Status,omitempty"`
	ForwardTo             string                 `xml:"ForwardTo,omitempty"`
	ForwardDLQTo          string                 `xml:"ForwardDeadLetteredMessagesTo,omitempty"`
	UserMetadata          string                 `xml:"UserMetadata,omitempty"`
	AutoDeleteOnIdle      string                 `xml:"AutoDeleteOnIdle,omitempty"`
	MessageCount          int64                  `xml:"MessageCount"`
	CreatedAt             string                 `xml:"CreatedAt,omitempty"`
	UpdatedAt             string                 `xml:"UpdatedAt,omitempty"`
	AccessedAt            string                 `xml:"AccessedAt,omitempty"`
	CountDetails          *atomCountDetails      `xml:"CountDetails,omitempty"`
	DefaultRule           *atomRuleDescriptionIn `xml:"DefaultRuleDescription,omitempty"`
}

type atomRuleDocumentIn struct {
	XMLName xml.Name          `xml:"http://schemas.microsoft.com/netservices/2010/10/servicebus/connect RuleDescription"`
	Filter  *atomRuleFilterIn `xml:"Filter,omitempty"`
	Action  *atomRuleActionIn `xml:"Action,omitempty"`
	Name    string            `xml:"Name,omitempty"`
}

type atomRuleDescriptionIn struct {
	Filter *atomRuleFilterIn `xml:"Filter,omitempty"`
	Action *atomRuleActionIn `xml:"Action,omitempty"`
	Name   string            `xml:"Name,omitempty"`
}

type atomRuleActionIn struct {
	NSIType            string           `xml:"http://www.w3.org/2001/XMLSchema-instance type,attr"`
	PlainType          string           `xml:"type,attr"`
	SQLExpression      string           `xml:"SqlExpression"`
	CompatibilityLevel int              `xml:"CompatibilityLevel"`
	Parameters         *atomRulePropsIn `xml:"Parameters"`
}

type atomRuleFilterIn struct {
	NSIType            string           `xml:"http://www.w3.org/2001/XMLSchema-instance type,attr"`
	PlainType          string           `xml:"type,attr"`
	SQLExpression      string           `xml:"SqlExpression"`
	CompatibilityLevel int              `xml:"CompatibilityLevel"`
	RequiresPreprocess bool             `xml:"RequiresPreprocessing"`
	Parameters         *atomRulePropsIn `xml:"Parameters"`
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
	Key   string           `xml:"Key"`
	Value atomTypedValueIn `xml:"Value"`
}

type atomTypedValueIn struct {
	NSIType   string `xml:"http://www.w3.org/2001/XMLSchema-instance type,attr"`
	PlainType string `xml:"type,attr"`
	Text      string `xml:",chardata"`
}

func (v atomTypedValueIn) valueType() string {
	if v.NSIType != "" {
		return v.NSIType
	}

	return v.PlainType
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

type decodedEntity struct {
	kind  string
	queue *mqdriver.AzureQueueSettings
	topic *mqdriver.AzureTopicSettings
}

func readAtomEntity(r *http.Request) (*decodedEntity, error) {
	return (atomDecoder{}).decodeEntity(r.Body)
}

type atomDecoder struct{}

func (dec atomDecoder) decodeEntity(r io.Reader) (*decodedEntity, error) {
	var out *decodedEntity

	err := dec.decodeEntryContent(r, func(xdec *xml.Decoder, se *xml.StartElement) error {
		var derr error

		out, derr = dec.decodeEntityElement(xdec, se)

		return derr
	})
	if err != nil {
		return nil, err
	}

	return out, nil
}

func (dec atomDecoder) decodeEntityElement(xdec *xml.Decoder, se *xml.StartElement) (*decodedEntity, error) {
	switch se.Name.Local {
	case "QueueDescription":
		var d atomQueueDescriptionIn
		if err := xdec.DecodeElement(&d, se); err != nil {
			return nil, err
		}

		q, err := dec.queueSettingsFromAtom(&d)
		if err != nil {
			return nil, err
		}

		return &decodedEntity{kind: atomKindQueue, queue: q}, nil
	case "TopicDescription":
		var d atomTopicDescriptionIn
		if err := xdec.DecodeElement(&d, se); err != nil {
			return nil, err
		}

		t, err := dec.topicSettingsFromAtom(&d)
		if err != nil {
			return nil, err
		}

		return &decodedEntity{kind: atomKindTopic, topic: t}, nil
	default:
		return nil, fmt.Errorf("%w: %s", errUnsupportedEntityDescription, se.Name.Local)
	}
}

func (dec atomDecoder) decodeEntryContent(r io.Reader, fn func(*xml.Decoder, *xml.StartElement) error) error {
	xdec := xml.NewDecoder(io.LimitReader(r, atomMaxBodyBytes))

	root, err := dec.firstChildStartElement(xdec)
	if err != nil {
		return err
	}

	if root.Name.Local != "entry" {
		return fmt.Errorf("%w: %s", errUnexpectedAtomRoot, root.Name.Local)
	}

	child, err := dec.findAtomContentChild(xdec)
	if err != nil {
		return err
	}

	if err := fn(xdec, child); err != nil {
		return err
	}

	return dec.finishAtomEnvelope(xdec)
}

func (atomDecoder) finishAtomEnvelope(xdec *xml.Decoder) error {
	// Close <content> and then <entry>, verifying matching end tags.
	if err := xdec.Skip(); err != nil {
		return err
	}

	if err := xdec.Skip(); err != nil {
		return err
	}

	for {
		tok, err := xdec.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}

		if err != nil {
			return err
		}

		switch t := tok.(type) {
		case xml.CharData:
			if strings.TrimSpace(string(t)) != "" {
				return errUnexpectedAtomRoot
			}
		case xml.Comment, xml.ProcInst:
		default:
			return errUnexpectedAtomRoot
		}
	}
}

func (atomDecoder) firstChildStartElement(dec *xml.Decoder) (*xml.StartElement, error) {
	for {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}

		switch t := tok.(type) {
		case xml.StartElement:
			return &t, nil
		case xml.EndElement:
			return nil, errMissingXMLElement
		}
	}
}

func (dec atomDecoder) findAtomContentChild(xdec *xml.Decoder) (*xml.StartElement, error) {
	for {
		tok, err := xdec.Token()
		if err != nil {
			return nil, err
		}

		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "content" {
				return dec.firstChildStartElement(xdec)
			}

			if err := xdec.Skip(); err != nil {
				return nil, err
			}
		case xml.EndElement:
			return nil, errMissingAtomContent
		}
	}
}

func readAtomSubscription(r *http.Request) (*mqdriver.AzureSubscriptionSettings, error) {
	var d atomSubscriptionDescriptionIn

	err := (atomDecoder{}).decodeEntryContent(r.Body, func(dec *xml.Decoder, se *xml.StartElement) error {
		return dec.DecodeElement(&d, se)
	})
	if err != nil {
		return nil, err
	}

	return subSettingsFromAtom(&d)
}

func readAtomRule(r *http.Request) (*mqdriver.AzureRuleSettings, error) {
	var doc atomRuleDocumentIn

	err := (atomDecoder{}).decodeEntryContent(r.Body, func(dec *xml.Decoder, se *xml.StartElement) error {
		return dec.DecodeElement(&doc, se)
	})
	if err != nil {
		return nil, err
	}

	return (atomDecoder{}).decodeRuleSettings(&atomRuleDescriptionIn{
		Filter: doc.Filter,
		Action: doc.Action,
		Name:   doc.Name,
	})
}

func (dec atomDecoder) queueSettingsFromAtom(d *atomQueueDescriptionIn) (*mqdriver.AzureQueueSettings, error) {
	authRules, err := dec.decodeAtomAuthRules(d.AuthorizationRules)
	if err != nil {
		return nil, err
	}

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
		UserMetadata:                        d.UserMetadata,
		RequiresDuplicateDetection:          d.RequiresDupDetect,
		RequiresSession:                     d.RequiresSession,
		DeadLetteringOnExpiration:           d.DLQOnExpiration,
		EnablePartitioning:                  d.EnablePartitioning,
		EnableExpress:                       d.EnableExpress,
		EnableBatchedOperations:             d.EnableBatchedOps,
		AuthorizationRules:                  authRules,
	}, nil
}

func (dec atomDecoder) topicSettingsFromAtom(d *atomTopicDescriptionIn) (*mqdriver.AzureTopicSettings, error) {
	authRules, err := dec.decodeAtomAuthRules(d.AuthorizationRules)
	if err != nil {
		return nil, err
	}

	return &mqdriver.AzureTopicSettings{
		Status:                              d.Status,
		MaxMessageSizeInKilobytes:           d.MaxMsgSizeKB,
		MaxSizeInMegabytes:                  d.MaxSizeInMegabytes,
		DefaultMessageTimeToLive:            d.DefaultMsgTTL,
		AutoDeleteOnIdle:                    d.AutoDeleteOnIdle,
		DuplicateDetectionHistoryTimeWindow: d.DupDetectWindow,
		UserMetadata:                        d.UserMetadata,
		RequiresDuplicateDetection:          d.RequiresDupDetect,
		EnablePartitioning:                  d.EnablePartitioning,
		EnableExpress:                       d.EnableExpress,
		EnableBatchedOperations:             d.EnableBatchedOps,
		SupportOrdering:                     d.SupportOrdering,
		AuthorizationRules:                  authRules,
	}, nil
}

func (atomDecoder) decodeAtomAuthRules(in []atomAuthorizationRuleIn) ([]mqdriver.AzureAuthorizationRule, error) {
	// Return a non-nil slice so Atom PUT always replaces the full rule set,
	// letting SDK updates clear all rules while ARM PUT (nil) preserves them.
	out := make([]mqdriver.AzureAuthorizationRule, 0, len(in))

	for i := range in {
		r := &in[i]
		if typ := r.ruleType(); typ != "" && !strings.EqualFold(typ, atomAuthRuleTypeSAS) {
			return nil, fmt.Errorf("%w: authorization rule type %s is not supported", errUnsupportedAtomFeature, typ)
		}

		out = append(out, mqdriver.AzureAuthorizationRule{
			Name:         r.KeyName,
			Rights:       r.Rights,
			PrimaryKey:   r.PrimaryKey,
			SecondaryKey: r.SecondaryKey,
		})
	}

	return out, nil
}

func atomAuthRulesFromDriver(rules []mqdriver.AzureAuthorizationRule) []atomAuthorizationRule {
	if len(rules) == 0 {
		return nil
	}

	out := make([]atomAuthorizationRule, 0, len(rules))

	for i := range rules {
		r := &rules[i]
		out = append(out, atomAuthorizationRule{
			XMLNSInstance: xmlSchemaInstanceNS,
			Type:          atomAuthRuleTypeSAS,
			ClaimType:     "SharedAccessKey",
			ClaimValue:    "None",
			Rights:        r.Rights,
			CreatedTime:   formatAtomTime(r.CreatedAt),
			ModifiedTime:  formatAtomTime(r.UpdatedAt),
			KeyName:       r.Name,
			PrimaryKey:    r.PrimaryKey,
			SecondaryKey:  r.SecondaryKey,
		})
	}

	return out
}

func subSettingsFromAtom(d *atomSubscriptionDescriptionIn) (*mqdriver.AzureSubscriptionSettings, error) {
	out := &mqdriver.AzureSubscriptionSettings{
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
		UserMetadata:               d.UserMetadata,
	}

	if d.DefaultRule != nil {
		rule, err := (atomDecoder{}).decodeRuleSettings(d.DefaultRule)
		if err != nil {
			return nil, err
		}

		out.DefaultRuleName = d.DefaultRule.Name
		out.DefaultRule = rule
	}

	return out, nil
}

func (dec atomDecoder) decodeRuleSettings(d *atomRuleDescriptionIn) (*mqdriver.AzureRuleSettings, error) {
	action, err := dec.decodeRuleAction(d.Action)
	if err != nil {
		return nil, err
	}

	out := &mqdriver.AzureRuleSettings{Action: action}

	if err := dec.decodeRuleFilter(d.Filter, out); err != nil {
		return nil, err
	}

	return out, nil
}

func (atomDecoder) decodeRuleAction(a *atomRuleActionIn) (*mqdriver.AzureSQLExpression, error) {
	if a == nil {
		return nil, nil
	}

	if a.Parameters != nil && len(a.Parameters.Items) > 0 {
		return nil, fmt.Errorf("%w: SQL action parameters are not supported", errUnsupportedAtomFeature)
	}

	if a.SQLExpression == "" {
		return nil, nil
	}

	return &mqdriver.AzureSQLExpression{
		Expression:         a.SQLExpression,
		CompatibilityLevel: a.CompatibilityLevel,
	}, nil
}

func (dec atomDecoder) decodeRuleFilter(f *atomRuleFilterIn, out *mqdriver.AzureRuleSettings) error {
	if f == nil {
		return nil
	}

	if f.Parameters != nil && len(f.Parameters.Items) > 0 {
		return fmt.Errorf("%w: SQL filter parameters are not supported", errUnsupportedAtomFeature)
	}

	switch ft := f.filterType(); {
	case strings.EqualFold(ft, atomFilterCorrelation):
		cf, err := dec.decodeCorrelationFilter(f)
		if err != nil {
			return err
		}

		out.FilterType = atomFilterCorrelation
		out.CorrelationFilter = cf
	case strings.EqualFold(ft, atomFilterTrue):
		out.FilterType = atomFilterSQL
		out.SQLFilter = &mqdriver.AzureSQLExpression{Expression: atomExprTrue}
	case strings.EqualFold(ft, atomFilterFalse):
		out.FilterType = atomFilterSQL
		out.SQLFilter = &mqdriver.AzureSQLExpression{Expression: atomExprFalse}
	case ft == "" || strings.EqualFold(ft, atomFilterSQL):
		out.FilterType = atomFilterSQL
		out.SQLFilter = &mqdriver.AzureSQLExpression{
			Expression:         f.SQLExpression,
			CompatibilityLevel: f.CompatibilityLevel,
			RequiresPreprocess: f.RequiresPreprocess,
		}
	default:
		out.FilterType = ft
	}

	return nil
}

func (dec atomDecoder) decodeCorrelationFilter(f *atomRuleFilterIn) (*mqdriver.AzureCorrelationFilter, error) {
	props, err := dec.decodeCorrelationProperties(f.Properties)
	if err != nil {
		return nil, err
	}

	return &mqdriver.AzureCorrelationFilter{
		CorrelationID:    f.CorrelationID,
		MessageID:        f.MessageID,
		To:               f.To,
		ReplyTo:          f.ReplyTo,
		Label:            f.Label,
		SessionID:        f.SessionID,
		ReplyToSessionID: f.ReplyToSessionID,
		ContentType:      f.ContentType,
		Properties:       props,
	}, nil
}

func (atomDecoder) decodeCorrelationProperties(props *atomRulePropsIn) (map[string]string, error) {
	if props == nil || len(props.Items) == 0 {
		return nil, nil
	}

	out := make(map[string]string, len(props.Items))

	for _, kv := range props.Items {
		typ := kv.Value.valueType()
		if typ != "" && !isXMLStringType(typ) {
			return nil, fmt.Errorf("%w: correlation property type %s is not supported", errUnsupportedAtomFeature, typ)
		}

		out[kv.Key] = kv.Value.Text
	}

	return out, nil
}

func isXMLStringType(typ string) bool {
	_, local, hasPrefix := strings.Cut(typ, ":")
	if !hasPrefix {
		local = typ
	}

	return strings.EqualFold(local, "string")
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
				AuthorizationRules: atomAuthRulesFromDriver(q.AuthorizationRules),
				Status:             s.Status,
				ForwardTo:          s.ForwardTo,
				ForwardDLQTo:       s.ForwardDeadLetteredTo,
				UserMetadata:       s.UserMetadata,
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
				AuthorizationRules: atomAuthRulesFromDriver(t.AuthorizationRules),
				Status:             s.Status,
				SupportOrdering:    s.SupportOrdering,
				UserMetadata:       s.UserMetadata,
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
				UserMetadata:          s.UserMetadata,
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

	switch {
	case rule.Settings.FilterType == atomFilterCorrelation:
		body.Filter = atomCorrelationFilterFromDriver(rule.Settings.CorrelationFilter)
	case rule.Settings.SQLFilter != nil:
		body.Filter = atomSQLFilterFromDriver(rule.Settings.SQLFilter)
	default:
		// Always emit <Filter> so azservicebus/admin does not panic reading desc.Filter.Type.
		body.Filter = &atomRuleFilter{
			XMLNSInstance: xmlSchemaInstanceNS,
			Type:          atomFilterTrue,
			SQLExpression: atomExprTrue,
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

func atomCorrelationFilterFromDriver(cf *mqdriver.AzureCorrelationFilter) *atomRuleFilter {
	out := &atomRuleFilter{
		XMLNSInstance: xmlSchemaInstanceNS,
		Type:          atomFilterCorrelation,
	}
	if cf == nil {
		return out
	}

	out.CorrelationID = cf.CorrelationID
	out.MessageID = cf.MessageID
	out.To = cf.To
	out.ReplyTo = cf.ReplyTo
	out.Label = cf.Label
	out.SessionID = cf.SessionID
	out.ReplyToSessionID = cf.ReplyToSessionID
	out.ContentType = cf.ContentType
	out.Properties = atomRulePropsFromMap(cf.Properties)

	return out
}

func atomSQLFilterFromDriver(sf *mqdriver.AzureSQLExpression) *atomRuleFilter {
	filterType := atomFilterSQL

	switch sf.Expression {
	case atomExprTrue:
		filterType = atomFilterTrue
	case atomExprFalse:
		filterType = atomFilterFalse
	}

	return &atomRuleFilter{
		XMLNSInstance:      xmlSchemaInstanceNS,
		Type:               filterType,
		SQLExpression:      sf.Expression,
		CompatibilityLevel: sf.CompatibilityLevel,
		RequiresPreprocess: sf.RequiresPreprocess,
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
