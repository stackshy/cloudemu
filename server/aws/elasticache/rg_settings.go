package elasticache

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
)

const (
	logDeliveryPrefix = "LogDeliveryConfigurations.LogDeliveryConfigurationRequest"
	formFalse         = "false"
)

// rgSettingsModifier is the AWS-only call that changes a replication group's
// snapshot and log delivery settings. The portable driver doesn't carry it.
type rgSettingsModifier interface {
	ModifyReplicationGroupSettings(
		ctx context.Context, id string, s cachedriver.ReplicationGroupSettings,
	) (*cachedriver.ReplicationGroup, error)
}

// rgSecurityGroupChecker validates security group ids up front, so a modify
// with an unknown one is rejected before any of its changes are applied.
type rgSecurityGroupChecker interface {
	CheckSecurityGroups(ctx context.Context, ids []string) error
}

type logDeliveryXML struct {
	LogType            string            `xml:"LogType"`
	DestinationType    string            `xml:"DestinationType"`
	DestinationDetails logDestinationXML `xml:"DestinationDetails"`
	LogFormat          string            `xml:"LogFormat"`
	Status             string            `xml:"Status"`
}

type logDestinationXML struct {
	CloudWatchLogsDetails *struct {
		LogGroup string `xml:"LogGroup"`
	} `xml:"CloudWatchLogsDetails,omitempty"`
	KinesisFirehoseDetails *struct {
		DeliveryStream string `xml:"DeliveryStream"`
	} `xml:"KinesisFirehoseDetails,omitempty"`
}

// parseRGSettings reads the encryption, backup and log delivery settings of a
// CreateReplicationGroup request into cfg.
func parseRGSettings(form url.Values, cfg *cachedriver.ReplicationGroupConfig) error {
	retention, err := parseOptionalInt(form, "SnapshotRetentionLimit")
	if err != nil {
		return err
	}

	if retention != nil {
		cfg.SnapshotRetentionLimit = *retention
	}

	cfg.AtRestEncryptionEnabled = form.Get("AtRestEncryptionEnabled") == formTrue
	cfg.TransitEncryptionEnabled = form.Get("TransitEncryptionEnabled") == formTrue
	cfg.AuthTokenEnabled = form.Get("AuthToken") != ""
	cfg.KmsKeyID = form.Get("KmsKeyId")
	cfg.SnapshotWindow = form.Get("SnapshotWindow")
	cfg.LogDelivery = parseLogDelivery(form)

	return nil
}

// parseRGSettingsChange reads the snapshot and log delivery fields of a
// ModifyReplicationGroup request. ok is false when the request changes none.
func parseRGSettingsChange(form url.Values) (cachedriver.ReplicationGroupSettings, bool, error) {
	var s cachedriver.ReplicationGroupSettings

	retention, err := parseOptionalInt(form, "SnapshotRetentionLimit")
	if err != nil {
		return s, false, err
	}

	s.SnapshotRetentionLimit = retention

	if form.Has("SnapshotWindow") {
		w := form.Get("SnapshotWindow")
		s.SnapshotWindow = &w
	}

	s.LogDelivery = parseLogDelivery(form)
	s.SecurityGroupIDs = awsquery.ListStrings(form, "SecurityGroupIds.SecurityGroupId")

	return s, s.SnapshotRetentionLimit != nil || s.SnapshotWindow != nil || len(s.LogDelivery) > 0 ||
		len(s.SecurityGroupIDs) > 0, nil
}

func parseOptionalInt(form url.Values, key string) (*int, error) {
	if !form.Has(key) {
		return nil, nil
	}

	n, err := strconv.Atoi(form.Get(key))
	if err != nil {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "Invalid %s %q: must be an integer", key, form.Get(key))
	}

	return &n, nil
}

// parseLogDelivery reads the LogDeliveryConfigurationRequest list. Enabled
// defaults to true, as on AWS.
func parseLogDelivery(form url.Values) []cachedriver.LogDeliveryRequest {
	indices := awsquery.CollectIndices(form, logDeliveryPrefix)
	out := make([]cachedriver.LogDeliveryRequest, 0, len(indices))

	for _, n := range indices {
		base := logDeliveryPrefix + "." + strconv.Itoa(n) + "."
		dest := form.Get(base + "DestinationDetails.CloudWatchLogsDetails.LogGroup")

		if dest == "" {
			dest = form.Get(base + "DestinationDetails.KinesisFirehoseDetails.DeliveryStream")
		}

		out = append(out, cachedriver.LogDeliveryRequest{
			LogDeliveryConfiguration: cachedriver.LogDeliveryConfiguration{
				LogType:         form.Get(base + "LogType"),
				DestinationType: form.Get(base + "DestinationType"),
				Destination:     dest,
				LogFormat:       form.Get(base + "LogFormat"),
			},
			Enabled: form.Get(base+"Enabled") != formFalse,
		})
	}

	return out
}

func toLogDeliveryXML(in []cachedriver.LogDeliveryConfiguration) []logDeliveryXML {
	out := make([]logDeliveryXML, 0, len(in))

	for _, c := range in {
		x := logDeliveryXML{LogType: c.LogType, DestinationType: c.DestinationType, LogFormat: c.LogFormat, Status: c.Status}
		if c.DestinationType == "kinesis-firehose" {
			x.DestinationDetails.KinesisFirehoseDetails = &struct {
				DeliveryStream string `xml:"DeliveryStream"`
			}{c.Destination}
		} else {
			x.DestinationDetails.CloudWatchLogsDetails = &struct {
				LogGroup string `xml:"LogGroup"`
			}{c.Destination}
		}

		out = append(out, x)
	}

	return out
}

// modifyRGSettings applies an already validated snapshot and log delivery
// change. It writes the error and returns false on failure.
func (h *Handler) modifyRGSettings(
	w http.ResponseWriter, r *http.Request, id string, change cachedriver.ReplicationGroupSettings,
) (*cachedriver.ReplicationGroup, bool) {
	mod, supported := h.cache.(rgSettingsModifier)
	if !supported {
		writeUnsupported(w, "replication group snapshot and log delivery settings")
		return nil, false
	}

	updated, err := mod.ModifyReplicationGroupSettings(r.Context(), id, change)
	if err != nil {
		writeErr(w, err)
		return nil, false
	}

	return updated, true
}
