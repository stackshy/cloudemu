package aps

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

func alertManagerNotFound(workspaceID string) error {
	return notFound(kindWorkspace, workspaceID, "alert manager definition not found in workspace %s", workspaceID)
}

func (m *Mock) viewAlertManager(d *driver.AlertManagerDefinition) *driver.AlertManagerDefinition {
	out := clone(d)
	out.Status = m.observe(d.Status, d.Updated, d.ModifiedAt)

	return out
}

// CreateAlertManagerDefinition sets the workspace's alert-manager definition,
// directly in the ACTIVE state. The definition is validated and then stored
// verbatim. A definition already present yields a ConflictException.
func (m *Mock) CreateAlertManagerDefinition(
	ctx context.Context, workspaceID, data string,
) (*driver.AlertManagerDefinition, error) {
	if err := checkClientToken(ctx, ""); err != nil {
		return nil, err
	}

	return m.setAlertManager(workspaceID, data, false)
}

// PutAlertManagerDefinition creates or replaces the workspace's alert-manager
// definition. On replace the createdAt is preserved; the blob and modifiedAt are
// updated.
func (m *Mock) PutAlertManagerDefinition(
	ctx context.Context, workspaceID, data string,
) (*driver.AlertManagerDefinition, error) {
	if err := checkClientToken(ctx, ""); err != nil {
		return nil, err
	}

	return updateOnce(ctx, m, []string{"put-alert-manager", workspaceID},
		func() (*driver.AlertManagerDefinition, error) {
			return m.DescribeAlertManagerDefinition(ctx, workspaceID)
		},
		func() (*driver.AlertManagerDefinition, error) { return m.setAlertManager(workspaceID, data, true) })
}

func (m *Mock) setAlertManager(workspaceID, data string, replace bool) (*driver.AlertManagerDefinition, error) {
	if _, err := m.getWorkspace(workspaceID); err != nil {
		return nil, err
	}

	if err := checkAlertManagerDefinition(workspaceID, data); err != nil {
		return nil, err
	}

	var result *driver.AlertManagerDefinition

	err := m.changeWorkspace(workspaceID, func(w *driver.Workspace) error {
		now := m.now()
		def := &driver.AlertManagerDefinition{Data: data, Status: driver.StatusActive, CreatedAt: now, ModifiedAt: now}

		if w.AlertManager != nil {
			if !replace {
				return conflict(kindWorkspace, workspaceID, "alert manager definition already exists in workspace %s", workspaceID)
			}

			def.CreatedAt, def.Updated = w.AlertManager.CreatedAt, true
		}

		w.AlertManager = def
		result = m.viewAlertManager(def)

		return nil
	})

	return result, err
}

// DescribeAlertManagerDefinition returns a copy of the workspace's alert-manager
// definition.
func (m *Mock) DescribeAlertManagerDefinition(
	_ context.Context, workspaceID string,
) (*driver.AlertManagerDefinition, error) {
	w, err := m.getWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}

	if w.AlertManager == nil {
		return nil, alertManagerNotFound(workspaceID)
	}

	return m.viewAlertManager(w.AlertManager), nil
}

// DeleteAlertManagerDefinition removes the workspace's alert-manager definition.
func (m *Mock) DeleteAlertManagerDefinition(ctx context.Context, workspaceID string) error {
	if err := checkClientToken(ctx, ""); err != nil {
		return err
	}

	return m.changeWorkspace(workspaceID, func(w *driver.Workspace) error {
		if w.AlertManager == nil {
			return alertManagerNotFound(workspaceID)
		}

		w.AlertManager = nil

		return nil
	})
}

// Default quotas on an alert-manager definition file.
const (
	maxInhibitionRules = 100
	maxRouteNodes      = 100
	maxTemplates       = 100
)

// groupByAll is the group_by entry that groups by every label.
const groupByAll = "..."

// alertManagerFile is the APS envelope around an Alertmanager configuration.
type alertManagerFile struct {
	TemplateFiles map[string]string `yaml:"template_files"`
	Config        string            `yaml:"alertmanager_config"`
}

// alertManagerConfig is the Alertmanager configuration inside the envelope.
// Sections that are not validated further are kept as raw nodes.
type alertManagerConfig struct {
	Global            yaml.Node           `yaml:"global"`
	Route             *alertRoute         `yaml:"route"`
	InhibitRules      []yaml.Node         `yaml:"inhibit_rules"`
	Receivers         []alertReceiver     `yaml:"receivers"`
	Templates         []string            `yaml:"templates"`
	MuteTimeIntervals []alertTimeInterval `yaml:"mute_time_intervals"`
	TimeIntervals     []alertTimeInterval `yaml:"time_intervals"`
}

type alertRoute struct {
	Receiver            string            `yaml:"receiver"`
	GroupBy             []string          `yaml:"group_by"`
	Match               map[string]string `yaml:"match"`
	MatchRE             map[string]string `yaml:"match_re"`
	Matchers            []string          `yaml:"matchers"`
	MuteTimeIntervals   []string          `yaml:"mute_time_intervals"`
	ActiveTimeIntervals []string          `yaml:"active_time_intervals"`
	Continue            bool              `yaml:"continue"`
	Routes              []*alertRoute     `yaml:"routes"`
	GroupWait           string            `yaml:"group_wait"`
	GroupInterval       string            `yaml:"group_interval"`
	RepeatInterval      string            `yaml:"repeat_interval"`
}

// alertReceiver is one receiver. Unsupported collects every key other than the
// two receiver types APS delivers to.
type alertReceiver struct {
	Name        string                 `yaml:"name"`
	SNS         []alertSNSConfig       `yaml:"sns_configs"`
	PagerDuty   []map[string]yaml.Node `yaml:"pagerduty_configs"`
	Unsupported map[string]yaml.Node   `yaml:",inline"`
}

// alertSNSConfig is one SNS integration. Rest holds the message settings, which
// are not validated.
type alertSNSConfig struct {
	APIURL      yaml.Node            `yaml:"api_url"`
	HTTPConfig  yaml.Node            `yaml:"http_config"`
	TopicArn    string               `yaml:"topic_arn"`
	PhoneNumber string               `yaml:"phone_number"`
	TargetArn   string               `yaml:"target_arn"`
	SigV4       map[string]string    `yaml:"sigv4"`
	Rest        map[string]yaml.Node `yaml:",inline"`
}

type alertTimeInterval struct {
	Name          string      `yaml:"name"`
	TimeIntervals []yaml.Node `yaml:"time_intervals"`
}

func malformedAlertManager(format string, args ...any) error {
	return validation("data", "Malformed alert manager definition: "+format, args...)
}

// checkAlertManagerDefinition validates a base64 alert-manager definition: the
// APS envelope, then the Alertmanager configuration in it the way Alertmanager
// loads one, plus APS's own restrictions on receivers. Matcher expressions and
// message templates are not parsed.
func checkAlertManagerDefinition(workspaceID, data string) error {
	raw, err := decodeDefinition("data", data)
	if err != nil {
		return err
	}

	var file alertManagerFile
	if err = decodeStrictYAML(raw, &file); err != nil {
		return malformedAlertManager("%v", err)
	}

	if strings.TrimSpace(file.Config) == "" {
		return malformedAlertManager("alertmanager_config is required")
	}

	var cfg alertManagerConfig
	if err = decodeStrictYAML([]byte(file.Config), &cfg); err != nil {
		return malformedAlertManager("alertmanager_config: %v", err)
	}

	if quotaErr := cfg.checkQuotas(workspaceID, len(file.TemplateFiles)); quotaErr != nil {
		return quotaErr
	}

	receivers, err := cfg.checkReceivers()
	if err != nil {
		return err
	}

	intervals, err := cfg.checkTimeIntervals()
	if err != nil {
		return err
	}

	return cfg.checkRoot(receivers, intervals)
}

func (c *alertManagerConfig) checkQuotas(workspaceID string, templates int) error {
	switch {
	case templates > maxTemplates:
		return quotaExceeded(kindWorkspace, workspaceID, quotaTemplates,
			"Limit exceeded. Maximum of %d templates in an alert manager definition.", maxTemplates)
	case len(c.InhibitRules) > maxInhibitionRules:
		return quotaExceeded(kindWorkspace, workspaceID, quotaInhibitionRules,
			"Limit exceeded. Maximum of %d inhibition rules in an alert manager definition.", maxInhibitionRules)
	case c.Route.nodes() > maxRouteNodes:
		return quotaExceeded(kindWorkspace, workspaceID, quotaRouteNodes,
			"Limit exceeded. Maximum of %d nodes in the alert manager routing tree.", maxRouteNodes)
	default:
		return nil
	}
}

// nodes counts the routes in the tree rooted at r.
func (r *alertRoute) nodes() int {
	if r == nil {
		return 0
	}

	n := 1
	for _, child := range r.Routes {
		n += child.nodes()
	}

	return n
}

// checkReceivers validates the receivers and returns their names.
func (c *alertManagerConfig) checkReceivers() (map[string]bool, error) {
	names := make(map[string]bool, len(c.Receivers))

	for i := range c.Receivers {
		r := &c.Receivers[i]

		if r.Name == "" {
			return nil, malformedAlertManager("missing name in receiver")
		}

		if names[r.Name] {
			return nil, malformedAlertManager("notification config name %q is not unique", r.Name)
		}

		names[r.Name] = true

		for key := range r.Unsupported {
			return nil, malformedAlertManager("receiver %q: %s is not supported, use sns_configs or pagerduty_configs", r.Name, key)
		}

		for j := range r.SNS {
			if err := r.SNS[j].check(r.Name); err != nil {
				return nil, err
			}
		}
	}

	return names, nil
}

func (s *alertSNSConfig) check(receiver string) error {
	targets := 0

	for _, t := range []string{s.TopicArn, s.PhoneNumber, s.TargetArn} {
		if t != "" {
			targets++
		}
	}

	switch {
	case !s.APIURL.IsZero() || !s.HTTPConfig.IsZero():
		return malformedAlertManager("receiver %q: api_url and http_config are not allowed in sns_configs", receiver)
	case targets != 1:
		return malformedAlertManager("receiver %q: must provide either a Target ARN, Topic ARN, or Phone Number for SNS config", receiver)
	case s.SigV4["region"] == "":
		return malformedAlertManager("receiver %q: sigv4 must have a region in sns_configs", receiver)
	default:
		return nil
	}
}

// checkTimeIntervals validates the named time intervals and returns their names.
func (c *alertManagerConfig) checkTimeIntervals() (map[string]bool, error) {
	names := map[string]bool{}

	for _, list := range [][]alertTimeInterval{c.MuteTimeIntervals, c.TimeIntervals} {
		for i := range list {
			name := list[i].Name

			if name == "" {
				return nil, malformedAlertManager("missing name in time interval")
			}

			if names[name] {
				return nil, malformedAlertManager("time interval %q is not unique", name)
			}

			names[name] = true
		}
	}

	return names, nil
}

func (c *alertManagerConfig) checkRoot(receivers, intervals map[string]bool) error {
	root := c.Route

	switch {
	case root == nil:
		return malformedAlertManager("no routes provided")
	case root.Receiver == "":
		return malformedAlertManager("root route must specify a default receiver")
	case len(root.Match)+len(root.MatchRE)+len(root.Matchers) > 0:
		return malformedAlertManager("root route must not have any matchers")
	case len(root.MuteTimeIntervals) > 0:
		return malformedAlertManager("root route must not have any mute time intervals")
	case len(root.ActiveTimeIntervals) > 0:
		return malformedAlertManager("root route must not have any active time intervals")
	default:
		return root.check(receivers, intervals)
	}
}

// check validates a route and everything below it.
func (r *alertRoute) check(receivers, intervals map[string]bool) error {
	if r == nil {
		return malformedAlertManager("empty route")
	}

	if r.Receiver != "" && !receivers[r.Receiver] {
		return malformedAlertManager("undefined receiver %q used in route", r.Receiver)
	}

	for _, name := range slices.Concat(r.MuteTimeIntervals, r.ActiveTimeIntervals) {
		if !intervals[name] {
			return malformedAlertManager("undefined time interval %q used in route", name)
		}
	}

	for _, step := range []func() error{r.checkGroupBy, r.checkMatch, r.checkTimers} {
		if err := step(); err != nil {
			return err
		}
	}

	for _, child := range r.Routes {
		if err := child.check(receivers, intervals); err != nil {
			return err
		}
	}

	return nil
}

func (r *alertRoute) checkGroupBy() error {
	seen := map[string]bool{}

	for _, label := range r.GroupBy {
		switch {
		case label == groupByAll && len(r.GroupBy) > 1:
			return malformedAlertManager("cannot have wildcard group_by (`...`) and other labels at the same time")
		case label != groupByAll && !isLabelName(label):
			return malformedAlertManager("invalid label name %q in group_by list", label)
		case seen[label]:
			return malformedAlertManager("duplicated label %q in group_by", label)
		}

		seen[label] = true
	}

	return nil
}

func (r *alertRoute) checkMatch() error {
	for label := range r.Match {
		if !isLabelName(label) {
			return malformedAlertManager("invalid label name %q", label)
		}
	}

	for label, expr := range r.MatchRE {
		if !isLabelName(label) {
			return malformedAlertManager("invalid label name %q", label)
		}

		if _, err := regexp.Compile("^(?:" + expr + ")$"); err != nil {
			return malformedAlertManager("invalid match_re for %q: %v", label, err)
		}
	}

	return nil
}

func (r *alertRoute) checkTimers() error {
	// parse returns the duration, or a negative one when it is unset.
	parse := func(key, value string) (time.Duration, error) {
		if value == "" {
			return -1, nil
		}

		d, ok := parsePromDuration(value)
		if !ok {
			return 0, malformedAlertManager("%s: not a valid duration string: %q", key, value)
		}

		return d, nil
	}

	if _, err := parse("group_wait", r.GroupWait); err != nil {
		return err
	}

	for key, value := range map[string]string{"group_interval": r.GroupInterval, "repeat_interval": r.RepeatInterval} {
		d, err := parse(key, value)
		if err != nil {
			return err
		}

		if d == 0 {
			return malformedAlertManager("%s cannot be zero", key)
		}
	}

	return nil
}
