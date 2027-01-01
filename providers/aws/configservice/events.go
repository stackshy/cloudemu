package configservice

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/awsevents"
	"github.com/stackshy/cloudemu/v2/services/configservice/driver"
	notifdriver "github.com/stackshy/cloudemu/v2/services/notification/driver"
)

// The EventBridge source and detail types Config publishes under.
const (
	eventSource           = "aws.config"
	eventItemChange       = "Config Configuration Item Change"
	eventComplianceChange = "Config Rules Compliance Change"
	eventSnapshotDelivery = "Config Configuration Snapshot Delivery Status"
)

// messageVersion is the version of the compliance message and the snapshot file.
const messageVersion = "1.0"

// maxSubject is the longest subject SNS accepts; Config truncates longer ones.
const maxSubject = 100

// TopicPublisher publishes to an SNS topic. The SNS mock satisfies it.
type TopicPublisher interface {
	Publish(ctx context.Context, input notifdriver.PublishInput) (*notifdriver.PublishOutput, error)
}

// SetEventPublisher wires the EventBridge default bus that receives Config's
// change events. Unwired, no events are published.
func (m *Mock) SetEventPublisher(p awsevents.Publisher) {
	m.events.SetPublisher(p)
}

// SetTopicPublisher wires the SNS backend behind a delivery channel's
// snsTopicARN. Unwired, no notifications are sent.
func (m *Mock) SetTopicPublisher(p TopicPublisher) {
	m.topics = p
}

// eventTime renders a time the way Config's messages do.
func eventTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

type itemChangeDetail struct {
	RecordVersion            string    `json:"recordVersion"`
	MessageType              string    `json:"messageType"`
	ConfigurationItemDiff    *itemDiff `json:"configurationItemDiff"`
	NotificationCreationTime string    `json:"notificationCreationTime"`
	ConfigurationItem        *itemJSON `json:"configurationItem"`
}

type itemDiff struct {
	ChangedProperties map[string]propertyChange `json:"changedProperties"`
	ChangeType        string                    `json:"changeType"`
}

type propertyChange struct {
	PreviousValue any    `json:"previousValue"`
	UpdatedValue  any    `json:"updatedValue"`
	ChangeType    string `json:"changeType"`
}

// itemJSON is a configuration item as it appears in change notifications and
// snapshot files.
type itemJSON struct {
	RelatedEvents                []string                   `json:"relatedEvents"`
	Relationships                []string                   `json:"relationships"`
	Configuration                json.RawMessage            `json:"configuration"`
	SupplementaryConfiguration   map[string]json.RawMessage `json:"supplementaryConfiguration"`
	Tags                         map[string]string          `json:"tags"`
	ConfigurationItemVersion     string                     `json:"configurationItemVersion"`
	ConfigurationItemCaptureTime string                     `json:"configurationItemCaptureTime"`
	ConfigurationStateID         int64                      `json:"configurationStateId"`
	AwsAccountID                 string                     `json:"awsAccountId"`
	ConfigurationItemStatus      string                     `json:"configurationItemStatus"`
	ResourceType                 string                     `json:"resourceType"`
	ResourceID                   string                     `json:"resourceId"`
	ResourceName                 string                     `json:"resourceName,omitempty"`
	ARN                          string                     `json:"ARN,omitempty"`
	AwsRegion                    string                     `json:"awsRegion"`
	AvailabilityZone             string                     `json:"availabilityZone,omitempty"`
	ConfigurationStateMd5Hash    string                     `json:"configurationStateMd5Hash"`
	ResourceCreationTime         string                     `json:"resourceCreationTime,omitempty"`
}

func toItemJSON(i *driver.ConfigurationItem) *itemJSON {
	out := &itemJSON{
		RelatedEvents:                []string{},
		Relationships:                []string{},
		Configuration:                json.RawMessage(orNull(i.Configuration)),
		SupplementaryConfiguration:   rawValues(i.SupplementaryConfig),
		Tags:                         copyTags(i.Tags),
		ConfigurationItemVersion:     itemVersion,
		ConfigurationItemCaptureTime: eventTime(i.CaptureTime),
		AwsAccountID:                 i.AccountID,
		ConfigurationItemStatus:      i.ConfigurationState,
		ResourceType:                 i.ResourceType,
		ResourceID:                   i.ResourceID,
		ResourceName:                 i.ResourceName,
		ARN:                          i.Arn,
		AwsRegion:                    i.AwsRegion,
		AvailabilityZone:             i.AvailabilityZone,
	}

	if id, err := strconv.ParseInt(i.StateID, 10, 64); err == nil {
		out.ConfigurationStateID = id
	}

	if out.Tags == nil {
		out.Tags = map[string]string{}
	}

	if !i.ResourceCreated.IsZero() {
		out.ResourceCreationTime = eventTime(i.ResourceCreated)
	}

	return out
}

// publishItemChanges sends one Configuration Item Change per change to
// EventBridge and to the delivery channel's topic. No lock may be held.
func (m *Mock) publishItemChanges(ctx context.Context, changes []itemChange) {
	verbs := map[string]string{changeCreate: "Created", changeUpdate: "Updated", changeDelete: "Deleted"}

	for i := range changes {
		c := &changes[i]
		detail := itemChangeDetail{
			RecordVersion:            itemVersion,
			MessageType:              "ConfigurationItemChangeNotification",
			ConfigurationItemDiff:    diffItems(c),
			NotificationCreationTime: eventTime(m.now()),
			ConfigurationItem:        toItemJSON(&c.item),
		}

		m.events.Emit(ctx, eventSource, eventItemChange, detail, resourceARNs(c.item.Arn)...)
		m.notify(ctx, fmt.Sprintf("%s %s %s in Account %s",
			c.item.ResourceType, c.item.ResourceID, verbs[c.kind], m.opts.AccountID), detail)
	}
}

func resourceARNs(arn string) []string {
	if arn == "" {
		return nil
	}

	return []string{arn}
}

// diffItems describes what changed. A new resource has no changed properties:
// everything about it is new.
func diffItems(c *itemChange) *itemDiff {
	d := &itemDiff{ChangedProperties: map[string]propertyChange{}, ChangeType: c.kind}
	if c.prev == nil {
		return d
	}

	diffFields(d.ChangedProperties, "Configuration", jsonFields(c.prev.Configuration), jsonFields(c.item.Configuration))
	diffFields(d.ChangedProperties, "SupplementaryConfiguration",
		supplementaryFields(c.prev.SupplementaryConfig), supplementaryFields(c.item.SupplementaryConfig))
	diffFields(d.ChangedProperties, "Tags", tagFields(c.prev.Tags), tagFields(c.item.Tags))

	return d
}

func jsonFields(doc string) map[string]any {
	out := map[string]any{}
	if json.Unmarshal([]byte(doc), &out) != nil {
		return map[string]any{}
	}

	// Config writes property paths with a leading capital.
	named := make(map[string]any, len(out))
	for k, v := range out {
		named[capitalize(k)] = v
	}

	return named
}

func supplementaryFields(in map[string]string) map[string]any {
	out := make(map[string]any, len(in))

	for k, doc := range in {
		var v any
		if json.Unmarshal([]byte(doc), &v) != nil {
			v = doc
		}

		out[k] = v
	}

	return out
}

func tagFields(in map[string]string) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}

	return out
}

func capitalize(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}

	r[0] = unicode.ToUpper(r[0])

	return string(r)
}

// diffFields adds one entry per changed field. A changed list is reported per
// element: the removed ones as DELETE and the added ones as CREATE, as Config
// does for security group rules.
func diffFields(out map[string]propertyChange, prefix string, before, after map[string]any) {
	for k, was := range before {
		now, ok := after[k]
		if !ok {
			out[prefix+"."+k] = propertyChange{PreviousValue: was, ChangeType: changeDelete}
			continue
		}

		if reflect.DeepEqual(was, now) {
			continue
		}

		wasList, wasOK := was.([]any)
		nowList, nowOK := now.([]any)

		if wasOK && nowOK {
			diffLists(out, prefix+"."+k, wasList, nowList)
			continue
		}

		out[prefix+"."+k] = propertyChange{PreviousValue: was, UpdatedValue: now, ChangeType: changeUpdate}
	}

	for k, now := range after {
		if _, ok := before[k]; !ok {
			out[prefix+"."+k] = propertyChange{UpdatedValue: now, ChangeType: changeCreate}
		}
	}
}

func diffLists(out map[string]propertyChange, path string, before, after []any) {
	n := 0

	for _, v := range missingFrom(before, after) {
		out[path+"."+strconv.Itoa(n)] = propertyChange{PreviousValue: v, ChangeType: changeDelete}
		n++
	}

	for _, v := range missingFrom(after, before) {
		out[path+"."+strconv.Itoa(n)] = propertyChange{UpdatedValue: v, ChangeType: changeCreate}
		n++
	}
}

// missingFrom returns the elements of list that other does not contain, counting
// duplicates.
func missingFrom(list, other []any) []any {
	used := make([]bool, len(other))

	var out []any

	for _, v := range list {
		found := false

		for i, w := range other {
			if !used[i] && reflect.DeepEqual(v, w) {
				used[i], found = true, true
				break
			}
		}

		if !found {
			out = append(out, v)
		}
	}

	return out
}

// complianceChange is one change of a resource's compliance with a rule. An
// empty compliance means there was no result.
type complianceChange struct {
	rule     driver.ConfigRule
	old, now *driver.Evaluation
}

type complianceChangeDetail struct {
	ResourceID               string           `json:"resourceId"`
	ResourceType             string           `json:"resourceType"`
	AwsRegion                string           `json:"awsRegion"`
	AwsAccountID             string           `json:"awsAccountId"`
	ConfigRuleName           string           `json:"configRuleName"`
	ConfigRuleARN            string           `json:"configRuleARN"`
	RecordVersion            string           `json:"recordVersion"`
	MessageType              string           `json:"messageType"`
	NewEvaluationResult      *evaluationEvent `json:"newEvaluationResult"`
	OldEvaluationResult      *evaluationEvent `json:"oldEvaluationResult,omitempty"`
	NotificationCreationTime string           `json:"notificationCreationTime"`
}

type evaluationEvent struct {
	EvaluationResultIdentifier evaluationIdentifier `json:"evaluationResultIdentifier"`
	ComplianceType             string               `json:"complianceType"`
	ResultRecordedTime         string               `json:"resultRecordedTime"`
	ConfigRuleInvokedTime      string               `json:"configRuleInvokedTime"`
	Annotation                 string               `json:"annotation,omitempty"`
}

type evaluationIdentifier struct {
	EvaluationResultQualifier evaluationQualifier `json:"evaluationResultQualifier"`
	OrderingTimestamp         string              `json:"orderingTimestamp"`
}

type evaluationQualifier struct {
	ConfigRuleName string `json:"configRuleName"`
	ResourceType   string `json:"resourceType"`
	ResourceID     string `json:"resourceId"`
}

func toEvaluationEvent(ruleName string, e *driver.Evaluation) *evaluationEvent {
	if e == nil {
		return nil
	}

	at := eventTime(e.OrderingTimestamp)

	return &evaluationEvent{
		EvaluationResultIdentifier: evaluationIdentifier{
			EvaluationResultQualifier: evaluationQualifier{
				ConfigRuleName: ruleName, ResourceType: e.ComplianceResourceType, ResourceID: e.ComplianceResourceID,
			},
			OrderingTimestamp: at,
		},
		ComplianceType:        e.ComplianceType,
		ResultRecordedTime:    at,
		ConfigRuleInvokedTime: at,
		Annotation:            e.Annotation,
	}
}

// publishComplianceChanges sends one Rules Compliance Change per change to
// EventBridge and to the delivery channel's topic. No lock may be held.
func (m *Mock) publishComplianceChanges(ctx context.Context, changes []complianceChange) {
	for i := range changes {
		c := &changes[i]
		detail := complianceChangeDetail{
			ResourceID:               c.now.ComplianceResourceID,
			ResourceType:             c.now.ComplianceResourceType,
			AwsRegion:                m.opts.Region,
			AwsAccountID:             m.opts.AccountID,
			ConfigRuleName:           c.rule.ConfigRuleName,
			ConfigRuleARN:            c.rule.ConfigRuleArn,
			RecordVersion:            messageVersion,
			MessageType:              "ComplianceChangeNotification",
			NewEvaluationResult:      toEvaluationEvent(c.rule.ConfigRuleName, c.now),
			OldEvaluationResult:      toEvaluationEvent(c.rule.ConfigRuleName, c.old),
			NotificationCreationTime: eventTime(m.now()),
		}

		m.events.Emit(ctx, eventSource, eventComplianceChange, detail)
		m.notify(ctx, fmt.Sprintf("%s %s is %s with %s in Account %s", c.now.ComplianceResourceType,
			c.now.ComplianceResourceID, c.now.ComplianceType, c.rule.ConfigRuleName, m.opts.AccountID), detail)
	}
}

// notify publishes message to the delivery channel's SNS topic, if it has one,
// and records the outcome on the channel. No lock may be held.
func (m *Mock) notify(ctx context.Context, subject string, message any) {
	if m.topics == nil {
		return
	}

	for _, k := range sortedKeys(m.channels.Keys()) {
		cd, ok := m.channels.Get(k)
		if !ok || cd.ch.SnsTopicARN == "" {
			continue
		}

		body, err := json.Marshal(message)
		if err != nil {
			continue
		}

		title := "[AWS Config:" + m.opts.Region + "] " + subject
		if len(title) > maxSubject {
			title = title[:maxSubject-len("...")] + "..."
		}

		topic, err := m.localTopic(cd.ch.SnsTopicARN)
		if err == nil {
			_, err = m.topics.Publish(ctx, notifdriver.PublishInput{TopicID: topic, Subject: title, Message: string(body)})
		}

		m.recordStream(cd, err)
	}
}

// localTopic returns the name of the topic an ARN stands for. Only topics of this
// account and Region are reachable: one elsewhere is not the topic here that has
// the same name.
func (m *Mock) localTopic(arn string) (string, error) {
	prefix := "sns:" + m.opts.Region + ":" + m.opts.AccountID + ":"

	_, rest, _ := strings.Cut(strings.TrimPrefix(arn, "arn:"), ":")
	if name, ok := strings.CutPrefix(rest, prefix); ok {
		return name, nil
	}

	return "", errors.Newf(errors.NotFound, "the topic %s is not in this account and Region", arn)
}

func (m *Mock) recordStream(cd *channelData, err error) {
	status, code, msg := driver.DeliverySuccess, "", ""
	if err != nil {
		status, code, msg = driver.DeliveryFailure, errorCode(err), errors.Message(err)
	}

	_ = m.editChannel(cd, func(cur *channelData) error {
		if cur.id != cd.id {
			return noSuchDeliveryChannel(cd.ch.Name)
		}

		if cur.ch.LastStatus != status {
			cur.ch.LastStatusChangeTime = m.now()
		}

		cur.ch.LastStatus, cur.ch.StreamErrorCode, cur.ch.StreamErrorMessage = status, code, msg

		return nil
	})
}
