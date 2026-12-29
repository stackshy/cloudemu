package monitoring

import (
	"context"
	"slices"
	"sort"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

const (
	labelEmail       = "email_address"
	labelChannelName = "channel_name"
	labelTopic       = "topic"
	labelURL         = "url"
	labelRoom        = "room_id"
)

// channelTypes lists the notification channel types and their required labels.
func channelTypes() map[string][]string {
	return map[string][]string{
		"email":             {labelEmail},
		"sms":               {"number"},
		"slack":             {labelChannelName},
		"pagerduty":         {"service_key"},
		channelTypePubSub:   {labelTopic},
		"webhook_tokenauth": {labelURL},
		"webhook_basicauth": {labelURL, "username", "password"},
		"campfire":          {labelRoom},
		"hipchat":           {labelRoom},
		"google_chat":       {"space"},
		"mobile_app":        {},
	}
}

func checkChannel(doc map[string]any) error {
	typ := str(doc, fieldType)

	required, ok := channelTypes()[typ]
	if !ok {
		return invalidField("notification_channel.type", "unknown channel type %q.", typ)
	}

	labels := strMap(doc, fieldLabels)
	for _, l := range required {
		if labels[l] == "" {
			return invalidField("notification_channel.labels", "label %q is required for type %q.", l, typ)
		}
	}

	return checkUserLabels(doc)
}

func (m *Mock) createChannelLocked(parent string, doc map[string]any) (map[string]any, error) {
	if err := checkChannel(doc); err != nil {
		return nil, err
	}

	setDefault(doc, fieldEnabled, true)

	labels := strMap(doc, fieldLabels)

	id, seq := nextID()
	name := parent + "/" + driver.GCPNotificationChannels + "/" + id
	m.channels.Set(id, &driver.NotificationChannelInfo{
		ID: id, Name: str(doc, fieldDisplayName), Type: str(doc, fieldType),
		Endpoint: channelEndpoint(labels), Tags: labels,
	})

	doc[fieldCreationRecord] = m.record(parent)
	m.resources.Set(name, &resource{Kind: kindChannelMeta, Parent: parent, Seq: seq, Doc: metaOf(doc)})

	return m.getChannelLocked(name)
}

// metaOf keeps the channel fields the portable channel model does not hold.
func metaOf(doc map[string]any) map[string]any {
	out := map[string]any{}

	for _, k := range []string{fieldDescription, fieldUserLabels, fieldEnabled, fieldCreationRecord, "mutationRecords"} {
		if v, ok := doc[k]; ok {
			out[k] = v
		}
	}

	return out
}

// channelEndpoint picks the delivery target from a channel's labels.
func channelEndpoint(labels map[string]string) string {
	for _, k := range []string{labelEmail, labelURL, labelChannelName, labelTopic} {
		if v, ok := labels[k]; ok {
			return v
		}
	}

	return ""
}

// channelProject returns the project that owns a channel. A channel created
// through the portable API has no record and belongs to the default project.
func (m *Mock) channelProjectLocked(id string) (string, *resource) {
	for name, r := range m.resources.All() {
		if r.Kind == kindChannelMeta && lastSegment(name) == id {
			return projectOf(name), r
		}
	}

	return m.opts.ProjectID, nil
}

func (m *Mock) getChannelLocked(name string) (map[string]any, error) {
	id := lastSegment(name)

	ch, ok := m.channels.Get(id)
	project, meta := m.channelProjectLocked(id)

	if !ok || project != projectOf(name) {
		return nil, notFound("NotificationChannel", name)
	}

	doc := map[string]any{fieldEnabled: true}
	if meta != nil {
		doc = cloneDoc(meta.Doc)
	}

	doc[fieldName] = name
	doc[fieldType] = ch.Type

	if ch.Name != "" {
		doc[fieldDisplayName] = ch.Name
	}

	if len(ch.Tags) > 0 {
		labels := map[string]any{}
		for k, v := range ch.Tags {
			labels[k] = v
		}

		doc[fieldLabels] = labels
	}

	return doc, nil
}

func (m *Mock) listChannelsLocked(parent string) []map[string]any {
	ids := m.channels.Keys()
	sort.Strings(ids)

	var out []map[string]any

	for _, id := range ids {
		if doc, err := m.getChannelLocked(parent + "/" + driver.GCPNotificationChannels + "/" + id); err == nil {
			out = append(out, doc)
		}
	}

	return out
}

func (m *Mock) updateChannelLocked(
	ctx context.Context, name string, patch map[string]any, mask []string,
) (map[string]any, error) {
	cur, err := m.getChannelLocked(name)
	if err != nil {
		return nil, err
	}

	// A patch without a mask only changes the fields it carries.
	if len(mask) == 0 {
		for k := range patch {
			if k != fieldName {
				mask = append(mask, k)
			}
		}
	}

	next := applyMask(cur, patch, mask)
	setDefault(next, fieldEnabled, true)

	if err := checkChannel(next); err != nil {
		return nil, err
	}

	records := append(list(cur, "mutationRecords"), m.record(projectsPrefix+projectOf(name)))
	next["mutationRecords"] = records

	labels := strMap(next, fieldLabels)

	if _, err := m.UpdateNotificationChannel(ctx, lastSegment(name), func(ch *driver.NotificationChannelInfo) {
		ch.Name = str(next, fieldDisplayName)
		ch.Type = str(next, fieldType)
		ch.Tags = labels
		ch.Endpoint = channelEndpoint(labels)
	}); err != nil {
		return nil, err
	}

	_, meta := m.channelProjectLocked(lastSegment(name))
	if meta == nil {
		_, seq := nextID()
		meta = &resource{Kind: kindChannelMeta, Parent: projectsPrefix + projectOf(name), Seq: seq}
	}

	m.resources.Set(name, &resource{Kind: kindChannelMeta, Parent: meta.Parent, Seq: meta.Seq, Doc: metaOf(next)})

	return m.getChannelLocked(name)
}

func (m *Mock) deleteChannelLocked(ctx context.Context, name string, force bool) error {
	if _, err := m.getChannelLocked(name); err != nil {
		return err
	}

	users := m.policiesUsing(name)
	if len(users) > 0 && !force {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"Cannot delete notification channel %s: it is referenced by %d alerting policies.", name, len(users))
	}

	for _, r := range users {
		if err := m.detachChannelLocked(ctx, r, name); err != nil {
			return err
		}
	}

	m.resources.Delete(name)

	return m.DeleteNotificationChannel(ctx, lastSegment(name))
}

// policiesUsing returns the alert policies that notify the channel.
func (m *Mock) policiesUsing(channel string) []*resource {
	var users []*resource

	for _, r := range m.resources.All() {
		if r.Kind == driver.GCPAlertPolicies && slices.Contains(strList(r.Doc, fieldChannels), channel) {
			users = append(users, r)
		}
	}

	return users
}

func (m *Mock) detachChannelLocked(ctx context.Context, r *resource, channel string) error {
	kept := slices.DeleteFunc(strList(r.Doc, fieldChannels), func(s string) bool { return s == channel })
	refs := make([]any, len(kept))

	for i, s := range kept {
		refs[i] = s
	}

	doc := cloneDoc(r.Doc)
	doc[fieldChannels] = refs
	m.resources.Set(str(doc, fieldName), &resource{Kind: r.Kind, Parent: r.Parent, Seq: r.Seq, Doc: doc})

	err := m.SetAlarmActions(ctx, lastSegment(str(doc, fieldName)), kept)
	if cerrors.IsNotFound(err) {
		return nil
	}

	return err
}

// channelDisabled reports whether the channel was switched off.
func (m *Mock) channelDisabled(ref string) bool {
	r, ok := m.resources.Get(ref)
	if !ok {
		return false
	}

	enabled, set := r.Doc[fieldEnabled].(bool)

	return set && !enabled
}
