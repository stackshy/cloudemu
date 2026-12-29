package cloudformation

import (
	"encoding/xml"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	cfn "github.com/stackshy/cloudemu/v2/services/cloudformation/driver"
)

// responseMetadata is the trailing <ResponseMetadata><RequestId/> every query
// response carries.
type responseMetadata struct {
	RequestID string `xml:"RequestId"`
}

func meta() responseMetadata { return responseMetadata{RequestID: awsquery.RequestID} }

// isoTime formats t the way CloudFormation renders timestamps; a zero time
// yields "".
func isoTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}

	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

// --- request parsing ---

// createInput reads a CreateStack form into the service input.
func createInput(form url.Values) cfn.CreateStackInput {
	// The SDKs send a whole number; anything else leaves the stack without a
	// timeout.
	timeout, _ := strconv.Atoi(form.Get("TimeoutInMinutes"))

	return cfn.CreateStackInput{
		StackName:    form.Get("StackName"),
		TemplateBody: form.Get("TemplateBody"),
		TemplateURL:  form.Get("TemplateURL"),
		Parameters:   parseParameters(form),
		Tags:         parseTags(form),
		Capabilities: awsquery.ListStrings(form, "Capabilities.member"),

		NotificationARNs: awsquery.ListStrings(form, "NotificationARNs.member"),

		OnFailure:                   form.Get("OnFailure"),
		DisableRollback:             formBool(form, "DisableRollback"),
		EnableTerminationProtection: formBool(form, "EnableTerminationProtection"),
		RetainExceptOnCreate:        formBool(form, "RetainExceptOnCreate"),

		StackPolicyBody:    form.Get("StackPolicyBody"),
		StackPolicyURL:     form.Get("StackPolicyURL"),
		ClientRequestToken: form.Get("ClientRequestToken"),
		TimeoutInMinutes:   timeout,
	}
}

// formBool reads a boolean form field. Absent is false.
func formBool(form url.Values, key string) bool {
	return strings.EqualFold(form.Get(key), "true")
}

func updateInput(form url.Values) cfn.UpdateStackInput {
	return cfn.UpdateStackInput{
		StackName:    form.Get("StackName"),
		TemplateBody: form.Get("TemplateBody"),
		TemplateURL:  form.Get("TemplateURL"),
		Parameters:   parseParameters(form),
		Tags:         parseTags(form),
		Capabilities: awsquery.ListStrings(form, "Capabilities.member"),

		UsePreviousTemplate:  formBool(form, "UsePreviousTemplate"),
		DisableRollback:      formBool(form, "DisableRollback"),
		RetainExceptOnCreate: formBool(form, "RetainExceptOnCreate"),
		NotificationARNs:     updateNotificationARNs(form),

		StackPolicyBody:             form.Get("StackPolicyBody"),
		StackPolicyURL:              form.Get("StackPolicyURL"),
		StackPolicyDuringUpdateBody: form.Get("StackPolicyDuringUpdateBody"),
		StackPolicyDuringUpdateURL:  form.Get("StackPolicyDuringUpdateURL"),
		ClientRequestToken:          form.Get("ClientRequestToken"),
	}
}

// updateNotificationARNs reads UpdateStack's topics. An empty list, which the
// SDK sends as a bare "NotificationARNs=", removes them. Absent keeps them.
func updateNotificationARNs(form url.Values) []string {
	arns := awsquery.ListStrings(form, "NotificationARNs.member")
	if arns == nil && form.Has("NotificationARNs") {
		return []string{}
	}

	return arns
}

func parseParameters(form url.Values) []cfn.Parameter {
	idx := awsquery.CollectIndices(form, "Parameters.member")
	if len(idx) == 0 {
		return nil
	}

	out := make([]cfn.Parameter, 0, len(idx))

	for _, i := range idx {
		base := "Parameters.member." + strconv.Itoa(i)

		key := form.Get(base + ".ParameterKey")
		if key == "" {
			continue
		}

		out = append(out, cfn.Parameter{
			Key: key, Value: form.Get(base + ".ParameterValue"),
			UsePreviousValue: strings.EqualFold(form.Get(base+".UsePreviousValue"), "true"),
		})
	}

	return out
}

func parseTags(form url.Values) map[string]string {
	idx := awsquery.CollectIndices(form, "Tags.member")
	if len(idx) == 0 {
		return nil
	}

	out := make(map[string]string, len(idx))

	for _, i := range idx {
		base := "Tags.member." + strconv.Itoa(i)

		key := form.Get(base + ".Key")
		if key != "" {
			out[key] = form.Get(base + ".Value")
		}
	}

	return out
}

// --- response DTOs ---

type stackIDResult struct {
	StackID string `xml:"StackId"`
}

type createStackResponse struct {
	XMLName xml.Name         `xml:"CreateStackResponse"`
	Xmlns   string           `xml:"xmlns,attr"`
	Result  stackIDResult    `xml:"CreateStackResult"`
	Meta    responseMetadata `xml:"ResponseMetadata"`
}

type updateStackResponse struct {
	XMLName xml.Name         `xml:"UpdateStackResponse"`
	Xmlns   string           `xml:"xmlns,attr"`
	Result  stackIDResult    `xml:"UpdateStackResult"`
	Meta    responseMetadata `xml:"ResponseMetadata"`
}

type continueUpdateRollbackResponse struct {
	XMLName xml.Name         `xml:"ContinueUpdateRollbackResponse"`
	Xmlns   string           `xml:"xmlns,attr"`
	Result  struct{}         `xml:"ContinueUpdateRollbackResult"`
	Meta    responseMetadata `xml:"ResponseMetadata"`
}

type deleteStackResponse struct {
	XMLName xml.Name         `xml:"DeleteStackResponse"`
	Xmlns   string           `xml:"xmlns,attr"`
	Meta    responseMetadata `xml:"ResponseMetadata"`
}

type parameterXML struct {
	ParameterKey   string `xml:"ParameterKey"`
	ParameterValue string `xml:"ParameterValue"`
	ResolvedValue  string `xml:"ResolvedValue,omitempty"`
}

type outputXML struct {
	OutputKey   string `xml:"OutputKey"`
	OutputValue string `xml:"OutputValue"`
	Description string `xml:"Description,omitempty"`
	ExportName  string `xml:"ExportName,omitempty"`
}

type tagXML struct {
	Key   string `xml:"Key"`
	Value string `xml:"Value"`
}

type stackXML struct {
	StackID           string         `xml:"StackId"`
	StackName         string         `xml:"StackName"`
	Description       string         `xml:"Description,omitempty"`
	CreationTime      string         `xml:"CreationTime"`
	LastUpdatedTime   string         `xml:"LastUpdatedTime,omitempty"`
	DeletionTime      string         `xml:"DeletionTime,omitempty"`
	StackStatus       string         `xml:"StackStatus"`
	StackStatusReason string         `xml:"StackStatusReason,omitempty"`
	DisableRollback   bool           `xml:"DisableRollback"`
	Parameters        []parameterXML `xml:"Parameters>member,omitempty"`
	Outputs           []outputXML    `xml:"Outputs>member,omitempty"`
	Tags              []tagXML       `xml:"Tags>member,omitempty"`
	Capabilities      []string       `xml:"Capabilities>member,omitempty"`
	NotificationARNs  []string       `xml:"NotificationARNs>member,omitempty"`
	ChangeSetID       string         `xml:"ChangeSetId,omitempty"`

	EnableTerminationProtection bool   `xml:"EnableTerminationProtection"`
	RetainExceptOnCreate        bool   `xml:"RetainExceptOnCreate"`
	DeletionMode                string `xml:"DeletionMode,omitempty"`
	TimeoutInMinutes            int    `xml:"TimeoutInMinutes,omitempty"`
}

type describeStacksResponse struct {
	XMLName xml.Name `xml:"DescribeStacksResponse"`
	Xmlns   string   `xml:"xmlns,attr"`
	Result  struct {
		Stacks []stackXML `xml:"Stacks>member"`
	} `xml:"DescribeStacksResult"`
	Meta responseMetadata `xml:"ResponseMetadata"`
}

type eventXML struct {
	StackID              string `xml:"StackId"`
	EventID              string `xml:"EventId"`
	StackName            string `xml:"StackName"`
	LogicalResourceID    string `xml:"LogicalResourceId"`
	PhysicalResourceID   string `xml:"PhysicalResourceId"`
	ResourceType         string `xml:"ResourceType"`
	Timestamp            string `xml:"Timestamp"`
	ResourceStatus       string `xml:"ResourceStatus"`
	ResourceStatusReason string `xml:"ResourceStatusReason,omitempty"`
	ClientRequestToken   string `xml:"ClientRequestToken,omitempty"`
}

type describeStackEventsResponse struct {
	XMLName xml.Name `xml:"DescribeStackEventsResponse"`
	Xmlns   string   `xml:"xmlns,attr"`
	Result  struct {
		StackEvents []eventXML `xml:"StackEvents>member"`
	} `xml:"DescribeStackEventsResult"`
	Meta responseMetadata `xml:"ResponseMetadata"`
}

type summaryXML struct {
	StackID             string `xml:"StackId"`
	StackName           string `xml:"StackName"`
	TemplateDescription string `xml:"TemplateDescription,omitempty"`
	CreationTime        string `xml:"CreationTime"`
	LastUpdatedTime     string `xml:"LastUpdatedTime,omitempty"`
	DeletionTime        string `xml:"DeletionTime,omitempty"`
	StackStatus         string `xml:"StackStatus"`
	StackStatusReason   string `xml:"StackStatusReason,omitempty"`
}

type listStacksResponse struct {
	XMLName xml.Name `xml:"ListStacksResponse"`
	Xmlns   string   `xml:"xmlns,attr"`
	Result  struct {
		StackSummaries []summaryXML `xml:"StackSummaries>member"`
	} `xml:"ListStacksResult"`
	Meta responseMetadata `xml:"ResponseMetadata"`
}

type resourceXML struct {
	StackID              string `xml:"StackId"`
	StackName            string `xml:"StackName"`
	LogicalResourceID    string `xml:"LogicalResourceId"`
	PhysicalResourceID   string `xml:"PhysicalResourceId"`
	ResourceType         string `xml:"ResourceType"`
	Timestamp            string `xml:"Timestamp"`
	ResourceStatus       string `xml:"ResourceStatus"`
	ResourceStatusReason string `xml:"ResourceStatusReason,omitempty"`
}

type describeStackResourcesResponse struct {
	XMLName xml.Name `xml:"DescribeStackResourcesResponse"`
	Xmlns   string   `xml:"xmlns,attr"`
	Result  struct {
		StackResources []resourceXML `xml:"StackResources>member"`
	} `xml:"DescribeStackResourcesResult"`
	Meta responseMetadata `xml:"ResponseMetadata"`
}

type resourceSummaryXML struct {
	LogicalResourceID    string `xml:"LogicalResourceId"`
	PhysicalResourceID   string `xml:"PhysicalResourceId"`
	ResourceType         string `xml:"ResourceType"`
	LastUpdatedTimestamp string `xml:"LastUpdatedTimestamp"`
	ResourceStatus       string `xml:"ResourceStatus"`
	ResourceStatusReason string `xml:"ResourceStatusReason,omitempty"`
}

type listStackResourcesResponse struct {
	XMLName xml.Name `xml:"ListStackResourcesResponse"`
	Xmlns   string   `xml:"xmlns,attr"`
	Result  struct {
		StackResourceSummaries []resourceSummaryXML `xml:"StackResourceSummaries>member"`
	} `xml:"ListStackResourcesResult"`
	Meta responseMetadata `xml:"ResponseMetadata"`
}

type getTemplateResponse struct {
	XMLName xml.Name `xml:"GetTemplateResponse"`
	Xmlns   string   `xml:"xmlns,attr"`
	Result  struct {
		TemplateBody string `xml:"TemplateBody"`
	} `xml:"GetTemplateResult"`
	Meta responseMetadata `xml:"ResponseMetadata"`
}

type templateParameterXML struct {
	ParameterKey string  `xml:"ParameterKey"`
	DefaultValue *string `xml:"DefaultValue,omitempty"`
	NoEcho       bool    `xml:"NoEcho"`
	Description  string  `xml:"Description,omitempty"`
}

type validateTemplateResponse struct {
	XMLName xml.Name `xml:"ValidateTemplateResponse"`
	Xmlns   string   `xml:"xmlns,attr"`
	Result  struct {
		Description        string                 `xml:"Description,omitempty"`
		Parameters         []templateParameterXML `xml:"Parameters>member"`
		Capabilities       []string               `xml:"Capabilities>member,omitempty"`
		CapabilitiesReason string                 `xml:"CapabilitiesReason,omitempty"`
		DeclaredTransforms []string               `xml:"DeclaredTransforms>member"`
	} `xml:"ValidateTemplateResult"`
	Meta responseMetadata `xml:"ResponseMetadata"`
}

type parameterDeclarationXML struct {
	ParameterKey  string  `xml:"ParameterKey"`
	DefaultValue  *string `xml:"DefaultValue,omitempty"`
	ParameterType string  `xml:"ParameterType"`
	NoEcho        bool    `xml:"NoEcho"`
	Description   string  `xml:"Description,omitempty"`
}

type getTemplateSummaryResponse struct {
	XMLName xml.Name `xml:"GetTemplateSummaryResponse"`
	Xmlns   string   `xml:"xmlns,attr"`
	Result  struct {
		Parameters         []parameterDeclarationXML `xml:"Parameters>member"`
		Description        string                    `xml:"Description,omitempty"`
		Capabilities       []string                  `xml:"Capabilities>member,omitempty"`
		CapabilitiesReason string                    `xml:"CapabilitiesReason,omitempty"`
		ResourceTypes      []string                  `xml:"ResourceTypes>member"`
		Version            string                    `xml:"Version,omitempty"`
		DeclaredTransforms []string                  `xml:"DeclaredTransforms>member"`
	} `xml:"GetTemplateSummaryResult"`
	Meta responseMetadata `xml:"ResponseMetadata"`
}

// --- mapping helpers ---

func toStackXML(s *cfn.Stack) stackXML {
	x := stackXML{
		StackID: s.ID, StackName: s.Name, Description: s.Description,
		CreationTime: isoTime(s.CreationTime), LastUpdatedTime: isoTime(s.LastUpdated),
		StackStatus: s.Status, StackStatusReason: s.StatusReason, DisableRollback: s.DisableRollback,
		Capabilities: s.Capabilities, NotificationARNs: s.NotificationARNs, ChangeSetID: s.ChangeSetID,
		DeletionTime: isoTime(s.DeletionTime), EnableTerminationProtection: s.EnableTerminationProtection,
		RetainExceptOnCreate: s.RetainExceptOnCreate, DeletionMode: s.DeletionMode,
		TimeoutInMinutes: s.TimeoutInMinutes,
	}

	for _, p := range s.Parameters {
		x.Parameters = append(x.Parameters, parameterXML{
			ParameterKey: p.Key, ParameterValue: p.Value, ResolvedValue: p.ResolvedValue,
		})
	}

	for _, o := range s.Outputs {
		x.Outputs = append(x.Outputs, outputXML{
			OutputKey: o.Key, OutputValue: o.Value, Description: o.Description, ExportName: o.ExportName,
		})
	}

	for k, v := range s.Tags {
		x.Tags = append(x.Tags, tagXML{Key: k, Value: v})
	}

	return x
}
