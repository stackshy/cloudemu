package vpc

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

const (
	subnetLogConfigTag = "cloudemu:gcpSubnetLogConfig"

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

// storedLogConfig returns the flow log settings kept in a subnetwork's tags, or
// nil when it has none.
func storedLogConfig(tags map[string]string) *subnetLogConfig {
	raw := tags[subnetLogConfigTag]
	if raw == "" {
		return nil
	}

	var c subnetLogConfig
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return nil
	}

	return &c
}

// mergeLogConfig returns the flow log settings in tags with the enableFlowLogs
// and logConfig fields of req merged over them, as a JSON merge patch: an omitted
// field stays and a null one is unset.
func mergeLogConfig(req *subnetworkRequest, tags map[string]string) (*subnetLogConfig, error) {
	merged := storedLogConfig(tags)
	if merged == nil || string(req.LogConfig) == jsonNull {
		merged = &subnetLogConfig{}
	}

	// enableFlowLogs is the older name of logConfig.enable, which wins when a
	// body has both.
	if req.EnableFlowLogs != nil {
		merged.Enable = req.EnableFlowLogs
	}

	if len(req.LogConfig) > 0 {
		if err := json.Unmarshal(req.LogConfig, merged); err != nil {
			return nil, err
		}
	}

	merged.setDefaults()

	return merged, nil
}

// checkFlowLogs validates the flow log fields of an insert or patch, merged over
// the settings in tags, and keeps the result in req.flowLogs for the tag
// builders. purpose is the subnetwork's purpose.
func checkFlowLogs(w http.ResponseWriter, req *subnetworkRequest, tags map[string]string, purpose string) bool {
	if req.EnableFlowLogs == nil && len(req.LogConfig) == 0 {
		return true
	}

	merged, err := mergeLogConfig(req, tags)
	if err != nil {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
		return false
	}

	// A list kept from an earlier request is dropped, not rejected, when metadata
	// moves away from CUSTOM_METADATA.
	if derefStr(merged.Metadata) != flowLogMetadataCustom && !sendsMetadataFields(req.LogConfig) {
		merged.MetadataFields = nil
	}

	if !checkLogConfig(w, merged, purpose) {
		return false
	}

	if b, err := json.Marshal(merged); err == nil && string(b) != "{}" {
		req.flowLogs = string(b)
	}

	return true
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
func checkLogConfig(w http.ResponseWriter, c *subnetLogConfig, purpose string) bool {
	const field = "resource.logConfig."

	if c.Enable != nil && *c.Enable && purpose == purposeRegionalManagedProxy {
		writeInvalidField(w, field+"enable", trueValue,
			"VPC flow logs are not supported on a subnetwork with purpose REGIONAL_MANAGED_PROXY.")

		return false
	}

	switch derefStr(c.AggregationInterval) {
	case "", defaultFlowLogInterval, "INTERVAL_30_SEC", "INTERVAL_1_MIN", "INTERVAL_5_MIN", "INTERVAL_10_MIN", "INTERVAL_15_MIN":
	default:
		writeInvalidField(w, field+"aggregationInterval", *c.AggregationInterval,
			"Must be INTERVAL_5_SEC, INTERVAL_30_SEC, INTERVAL_1_MIN, INTERVAL_5_MIN, INTERVAL_10_MIN or INTERVAL_15_MIN.")

		return false
	}

	if s := c.FlowSampling; s != nil && (*s < 0 || *s > maxFlowLogSampling) {
		writeInvalidField(w, field+"flowSampling", strconv.FormatFloat(*s, 'g', -1, 64), "Must be between 0 and 1.")
		return false
	}

	return checkLogMetadata(w, field, derefStr(c.Metadata), c.MetadataFields)
}

// checkLogMetadata validates the metadata setting, and that metadataFields comes
// only with CUSTOM_METADATA.
func checkLogMetadata(w http.ResponseWriter, field, metadata string, metadataFields []string) bool {
	switch metadata {
	case "", flowLogMetadataExclude, flowLogMetadataInclude, flowLogMetadataCustom:
	default:
		writeInvalidField(w, field+"metadata", metadata,
			"Must be EXCLUDE_ALL_METADATA, INCLUDE_ALL_METADATA or CUSTOM_METADATA.")

		return false
	}

	if len(metadataFields) > 0 && metadata != flowLogMetadataCustom {
		writeInvalidField(w, field+"metadataFields", strings.Join(metadataFields, ","),
			"Can only be specified when metadata is CUSTOM_METADATA.")

		return false
	}

	return true
}
