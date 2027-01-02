package vpc

import (
	"encoding/json"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

const (
	flowLogMetadataExclude = "EXCLUDE_ALL_METADATA"
	flowLogMetadataInclude = "INCLUDE_ALL_METADATA"
	flowLogMetadataCustom  = "CUSTOM_METADATA"

	defaultFlowLogInterval = "INTERVAL_5_SEC"
	defaultFlowLogSampling = 0.5
	maxFlowLogSampling     = 1
)

// subnetLogConfig is a subnetwork's logConfig block, its VPC flow log settings.
// A nil field was never set and does not read back.
type subnetLogConfig struct {
	Enable              *bool    `json:"enable,omitempty"`
	AggregationInterval *string  `json:"aggregationInterval,omitempty"`
	FlowSampling        *float64 `json:"flowSampling,omitempty"`
	Metadata            *string  `json:"metadata,omitempty"`
	MetadataFields      []string `json:"metadataFields,omitempty"`
	FilterExpr          *string  `json:"filterExpr,omitempty"`
}

// mergeFlowLogs validates the flow log fields of an insert or patch, merged over
// the stored settings, and returns the result as JSON. It is empty when the
// request has none or clears them. purpose is the subnetwork's purpose.
func mergeFlowLogs(enable *bool, logConfig json.RawMessage, stored, purpose string) (string, error) {
	if enable == nil && len(logConfig) == 0 {
		return "", nil
	}

	merged, err := mergeLogConfig(enable, logConfig, stored)
	if err != nil {
		return "", cerrors.New(cerrors.InvalidArgument, err.Error())
	}

	// Only what this request sends is refused: settings stored earlier stay when
	// logging is turned off.
	if err := checkSentSettings(logConfig, merged); err != nil {
		return "", err
	}

	// A list kept from an earlier request is dropped, not rejected, when metadata
	// moves away from CUSTOM_METADATA.
	if strOf(merged.Metadata) != flowLogMetadataCustom && !sendsMetadataFields(logConfig) {
		merged.MetadataFields = nil
	}

	if invalid := checkLogConfig(merged, purpose); invalid != nil {
		return "", invalid
	}

	if b, err := json.Marshal(merged); err == nil && string(b) != "{}" {
		return string(b), nil
	}

	return "", nil
}

// mergeLogConfig returns the stored flow log settings with the enableFlowLogs
// and logConfig fields of a request merged over them, as a JSON merge patch: an
// omitted field stays and a null one is unset.
func mergeLogConfig(enable *bool, logConfig json.RawMessage, stored string) (*subnetLogConfig, error) {
	merged := storedLogConfig(stored)
	if merged == nil || strings.Trim(string(logConfig), " \t\r\n") == "null" {
		merged = &subnetLogConfig{}
	}

	// enableFlowLogs is the older name of logConfig.enable, which wins when a
	// body has both.
	// The value is copied: decoding logConfig writes into it.
	if enable != nil {
		v := *enable
		merged.Enable = &v
	}

	if len(logConfig) > 0 {
		if err := json.Unmarshal(logConfig, merged); err != nil {
			return nil, err
		}
	}

	merged.setDefaults()

	return merged, nil
}

// checkSentSettings refuses a logConfig setting sent while logging is off
// (subnetworks reference, "Can only be specified if VPC flow logging for this
// subnetwork is enabled").
func checkSentSettings(raw json.RawMessage, merged *subnetLogConfig) error {
	if len(raw) == 0 || (merged.Enable != nil && *merged.Enable) {
		return nil
	}

	var sent subnetLogConfig
	if err := json.Unmarshal(raw, &sent); err != nil {
		return cerrors.New(cerrors.InvalidArgument, err.Error())
	}

	var field string

	switch {
	case sent.AggregationInterval != nil:
		field = "aggregationInterval"
	case sent.FlowSampling != nil:
		field = "flowSampling"
	case sent.Metadata != nil:
		field = "metadata"
	case len(sent.MetadataFields) > 0:
		field = "metadataFields"
	case sent.FilterExpr != nil:
		field = "filterExpr"
	default:
		return nil
	}

	return invalidField("resource.logConfig."+field, "",
		"Can only be specified if VPC flow logging for this subnetwork is enabled.")
}

// storedLogConfig decodes stored flow log settings, or returns nil when there
// are none.
func storedLogConfig(stored string) *subnetLogConfig {
	var c subnetLogConfig
	if stored == "" || json.Unmarshal([]byte(stored), &c) != nil {
		return nil
	}

	return &c
}

// sendsMetadataFields reports whether a logConfig body itself has metadataFields.
func sendsMetadataFields(raw json.RawMessage) bool {
	var sent subnetLogConfig

	return json.Unmarshal(raw, &sent) == nil && len(sent.MetadataFields) > 0
}

// setDefaults fills in the settings the API documents a default for. They apply
// only while logging is on.
func (c *subnetLogConfig) setDefaults() {
	if c.Enable == nil || !*c.Enable {
		return
	}

	if c.AggregationInterval == nil {
		v := defaultFlowLogInterval
		c.AggregationInterval = &v
	}

	if c.FlowSampling == nil {
		v := defaultFlowLogSampling
		c.FlowSampling = &v
	}

	if c.Metadata == nil {
		v := flowLogMetadataExclude
		c.Metadata = &v
	}
}

// checkLogConfig validates merged flow log settings.
func checkLogConfig(c *subnetLogConfig, purpose string) error {
	const field = "resource.logConfig."

	if c.Enable != nil && *c.Enable && purpose == purposeRegionalManagedProxy {
		return invalidField(field+"enable", "true",
			"VPC flow logs are not supported on a subnetwork with purpose REGIONAL_MANAGED_PROXY.")
	}

	switch interval := strOf(c.AggregationInterval); interval {
	case "", defaultFlowLogInterval, "INTERVAL_30_SEC", "INTERVAL_1_MIN", "INTERVAL_5_MIN", "INTERVAL_10_MIN", "INTERVAL_15_MIN":
	default:
		return invalidField(field+"aggregationInterval", interval,
			"Must be INTERVAL_5_SEC, INTERVAL_30_SEC, INTERVAL_1_MIN, INTERVAL_5_MIN, INTERVAL_10_MIN or INTERVAL_15_MIN.")
	}

	if s := c.FlowSampling; s != nil && (*s < 0 || *s > maxFlowLogSampling) {
		return invalidField(field+"flowSampling", strconv.FormatFloat(*s, 'g', -1, 64), "Must be between 0 and 1.")
	}

	return checkLogMetadata(field, strOf(c.Metadata), c.MetadataFields)
}

// checkLogMetadata validates the metadata setting, and that metadataFields comes
// only with CUSTOM_METADATA.
func checkLogMetadata(field, metadata string, metadataFields []string) error {
	switch metadata {
	case "", flowLogMetadataExclude, flowLogMetadataInclude, flowLogMetadataCustom:
	default:
		return invalidField(field+"metadata", metadata,
			"Must be EXCLUDE_ALL_METADATA, INCLUDE_ALL_METADATA or CUSTOM_METADATA.")
	}

	if len(metadataFields) > 0 && metadata != flowLogMetadataCustom {
		return invalidField(field+"metadataFields", strings.Join(metadataFields, ","),
			"Can only be specified when metadata is CUSTOM_METADATA.")
	}

	return nil
}

// strOf returns the pointed-to string, or "" when the pointer is nil.
func strOf(p *string) string {
	if p == nil {
		return ""
	}

	return *p
}
