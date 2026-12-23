package redshift

import (
	"context"
	"encoding/xml"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	redshiftprovider "github.com/stackshy/cloudemu/v2/providers/aws/redshift"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const (
	scheduledActive   = "ACTIVE"
	scheduledDisabled = "DISABLED"
)

// scheduledActionManager is the AWS-only scheduled action surface.
type scheduledActionManager interface {
	CreateScheduledAction(
		ctx context.Context, name string, in redshiftprovider.ScheduledActionInput,
	) (*redshiftprovider.ScheduledAction, error)
	ModifyScheduledAction(
		ctx context.Context, name string, in redshiftprovider.ScheduledActionInput,
	) (*redshiftprovider.ScheduledAction, error)
	DescribeScheduledActions(
		ctx context.Context, f redshiftprovider.ScheduledActionFilter,
	) ([]redshiftprovider.ScheduledAction, error)
	DeleteScheduledAction(ctx context.Context, name string) error
}

type targetClusterXML struct {
	ClusterIdentifier string `xml:"ClusterIdentifier"`
}

type targetResizeXML struct {
	ClusterIdentifier string `xml:"ClusterIdentifier"`
	ClusterType       string `xml:"ClusterType,omitempty"`
	NodeType          string `xml:"NodeType,omitempty"`
	NumberOfNodes     int    `xml:"NumberOfNodes,omitempty"`
	Classic           *bool  `xml:"Classic,omitempty"`
}

type targetActionXML struct {
	PauseCluster  *targetClusterXML `xml:"PauseCluster,omitempty"`
	ResumeCluster *targetClusterXML `xml:"ResumeCluster,omitempty"`
	ResizeCluster *targetResizeXML  `xml:"ResizeCluster,omitempty"`
}

type scheduledActionXML struct {
	Name            string          `xml:"ScheduledActionName"`
	Schedule        string          `xml:"Schedule"`
	IamRole         string          `xml:"IamRole"`
	Description     string          `xml:"ScheduledActionDescription,omitempty"`
	State           string          `xml:"State"`
	StartTime       string          `xml:"StartTime,omitempty"`
	EndTime         string          `xml:"EndTime,omitempty"`
	NextInvocations []string        `xml:"NextInvocations>ScheduledActionTime"`
	TargetAction    targetActionXML `xml:"TargetAction"`
}

type createScheduledActionResponse struct {
	XMLName  xml.Name           `xml:"CreateScheduledActionResponse"`
	Xmlns    string             `xml:"xmlns,attr"`
	Result   scheduledActionXML `xml:"CreateScheduledActionResult"`
	Metadata responseMetadata   `xml:"ResponseMetadata"`
}

type modifyScheduledActionResponse struct {
	XMLName  xml.Name           `xml:"ModifyScheduledActionResponse"`
	Xmlns    string             `xml:"xmlns,attr"`
	Result   scheduledActionXML `xml:"ModifyScheduledActionResult"`
	Metadata responseMetadata   `xml:"ResponseMetadata"`
}

type describeScheduledActionsResponse struct {
	XMLName  xml.Name             `xml:"DescribeScheduledActionsResponse"`
	Xmlns    string               `xml:"xmlns,attr"`
	Actions  []scheduledActionXML `xml:"DescribeScheduledActionsResult>ScheduledActions>ScheduledAction"`
	Marker   string               `xml:"DescribeScheduledActionsResult>Marker,omitempty"`
	Metadata responseMetadata     `xml:"ResponseMetadata"`
}

type deleteScheduledActionResponse struct {
	XMLName  xml.Name         `xml:"DeleteScheduledActionResponse"`
	Xmlns    string           `xml:"xmlns,attr"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

// optionalTimeText renders t, or nothing when it is not set.
func optionalTimeText(t time.Time) string {
	if t.IsZero() {
		return ""
	}

	return t.UTC().Format(timeLayout)
}

func toScheduledActionXML(a *redshiftprovider.ScheduledAction) scheduledActionXML {
	out := scheduledActionXML{
		Name:        a.Name,
		Schedule:    a.Schedule,
		IamRole:     a.IAMRole,
		Description: a.Description,
		State:       scheduledDisabled,
		StartTime:   optionalTimeText(a.StartTime),
		EndTime:     optionalTimeText(a.EndTime),
	}

	if a.Enabled {
		out.State = scheduledActive
	}

	for _, t := range a.NextInvocations {
		out.NextInvocations = append(out.NextInvocations, t.UTC().Format(timeLayout))
	}

	target := &targetClusterXML{ClusterIdentifier: a.Target.ClusterID}

	switch a.Target.Type {
	case redshiftprovider.TargetPauseCluster:
		out.TargetAction.PauseCluster = target
	case redshiftprovider.TargetResumeCluster:
		out.TargetAction.ResumeCluster = target
	case redshiftprovider.TargetResizeCluster:
		out.TargetAction.ResizeCluster = &targetResizeXML{
			ClusterIdentifier: a.Target.ClusterID,
			ClusterType:       a.Target.Resize.ClusterType,
			NodeType:          a.Target.Resize.NodeType,
			NumberOfNodes:     a.Target.Resize.NumberOfNodes,
			Classic:           a.Target.Resize.Classic,
		}
	}

	return out
}

// targetActionFromForm reads TargetAction.<Type>.<Field>. It returns nil when
// no target was sent, and an error when more than one was.
func targetActionFromForm(form url.Values) (*redshiftprovider.TargetAction, error) {
	const prefix = "TargetAction."

	kind := ""

	for key := range form {
		rest, ok := strings.CutPrefix(key, prefix)
		if !ok {
			continue
		}

		name, _, _ := strings.Cut(rest, ".")
		if kind != "" && kind != name {
			return nil, rdbdriver.NewParameterCombinationError("TargetAction takes exactly one of " +
				"PauseCluster, ResumeCluster or ResizeCluster")
		}

		kind = name
	}

	if kind == "" {
		return nil, nil //nolint:nilnil // nil means no target was sent.
	}

	base := prefix + kind + "."
	target := &redshiftprovider.TargetAction{Type: kind, ClusterID: form.Get(base + "ClusterIdentifier")}

	if kind == redshiftprovider.TargetResizeCluster {
		resize := resizeInput(form, base)
		target.Resize = &resize
	}

	return target, nil
}

func scheduledActionInput(form url.Values) (redshiftprovider.ScheduledActionInput, error) {
	in := redshiftprovider.ScheduledActionInput{
		Schedule:    optionalFormString(form, "Schedule"),
		IAMRole:     optionalFormString(form, "IamRole"),
		Description: optionalFormString(form, "ScheduledActionDescription"),
		Enable:      optionalFormBool(form, "Enable"),
	}

	var err error

	if in.StartTime, err = optionalFormTime(form, "StartTime"); err != nil {
		return in, err
	}

	if in.EndTime, err = optionalFormTime(form, "EndTime"); err != nil {
		return in, err
	}

	in.Target, err = targetActionFromForm(form)

	return in, err
}

// saveScheduledAction reads the parameters, calls save (create or modify), and
// renders the result. It writes any error itself and then returns false.
func (h *Handler) saveScheduledAction(
	w http.ResponseWriter, r *http.Request,
	save func(scheduledActionManager, context.Context, string, redshiftprovider.ScheduledActionInput) (
		*redshiftprovider.ScheduledAction, error),
) (scheduledActionXML, bool) {
	mgr, ok := h.db.(scheduledActionManager)
	if !ok {
		writeUnsupported(w, r)
		return scheduledActionXML{}, false
	}

	in, err := scheduledActionInput(r.Form)
	if err != nil {
		writeErr(w, err)
		return scheduledActionXML{}, false
	}

	saved, err := save(mgr, r.Context(), r.Form.Get("ScheduledActionName"), in)
	if err != nil {
		writeErr(w, err)
		return scheduledActionXML{}, false
	}

	return toScheduledActionXML(saved), true
}

func (h *Handler) createScheduledAction(w http.ResponseWriter, r *http.Request) {
	out, ok := h.saveScheduledAction(w, r, scheduledActionManager.CreateScheduledAction)
	if !ok {
		return
	}

	awsquery.WriteXMLResponse(w, createScheduledActionResponse{
		Xmlns: Namespace, Result: out, Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

func (h *Handler) modifyScheduledAction(w http.ResponseWriter, r *http.Request) {
	out, ok := h.saveScheduledAction(w, r, scheduledActionManager.ModifyScheduledAction)
	if !ok {
		return
	}

	awsquery.WriteXMLResponse(w, modifyScheduledActionResponse{
		Xmlns: Namespace, Result: out, Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

// scheduledActionFilters reads Filters.ScheduledActionFilter.N.Name and
// Values.item.N.
func scheduledActionFilters(form url.Values) map[string][]string {
	const prefix = "Filters.ScheduledActionFilter"

	out := map[string][]string{}

	for _, n := range awsquery.CollectIndices(form, prefix) {
		base := prefix + "." + strconv.Itoa(n)
		name := form.Get(base + ".Name")
		out[name] = append(out[name], awsquery.ListStrings(form, base+".Values.item")...)
	}

	return out
}

func (h *Handler) describeScheduledActions(w http.ResponseWriter, r *http.Request) {
	mgr, ok := h.db.(scheduledActionManager)
	if !ok {
		writeUnsupported(w, r)
		return
	}

	start, end, err := formTimeRange(r.Form)
	if err != nil {
		writeErr(w, err)
		return
	}

	actions, err := mgr.DescribeScheduledActions(r.Context(), redshiftprovider.ScheduledActionFilter{
		Name:       r.Form.Get("ScheduledActionName"),
		TargetType: r.Form.Get("TargetActionType"),
		Active:     optionalFormBool(r.Form, "Active"),
		StartTime:  start,
		EndTime:    end,
		Filters:    scheduledActionFilters(r.Form),
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	out, marker, ok := renderPage(w, r, actions,
		func(a redshiftprovider.ScheduledAction) string { return a.Name }, toScheduledActionXML)
	if !ok {
		return
	}

	awsquery.WriteXMLResponse(w, describeScheduledActionsResponse{
		Xmlns: Namespace, Actions: out, Marker: marker, Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

func (h *Handler) deleteScheduledAction(w http.ResponseWriter, r *http.Request) {
	mgr, ok := h.db.(scheduledActionManager)
	if !ok {
		writeUnsupported(w, r)
		return
	}

	if err := mgr.DeleteScheduledAction(r.Context(), r.Form.Get("ScheduledActionName")); err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, deleteScheduledActionResponse{
		Xmlns: Namespace, Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}
