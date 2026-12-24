package gke

import (
	"encoding/json"
	"maps"

	corev1 "k8s.io/api/core/v1"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Keys of the node_config blocks the emulator reads. Every other block in a
// NodeConfig's Extra is stored and returned as sent.
const (
	taintsKey           = "taints"
	kubeletConfigKey    = "kubeletConfig"
	workloadMetadataKey = "workloadMetadataConfig"
	nodeImageConfigKey  = "nodeImageConfig"
)

// taintEffects maps GKE's NodeTaint effect names to Kubernetes ones.
var taintEffects = map[string]corev1.TaintEffect{ //nolint:gochecknoglobals // read-only table.
	"NO_SCHEDULE":        corev1.TaintEffectNoSchedule,
	"PREFER_NO_SCHEDULE": corev1.TaintEffectPreferNoSchedule,
	"NO_EXECUTE":         corev1.TaintEffectNoExecute,
}

// NodeTaint mirrors container/v1.NodeTaint.
type NodeTaint struct {
	Key    string `json:"key,omitempty"`
	Value  string `json:"value,omitempty"`
	Effect string `json:"effect,omitempty"`
}

func parseTaints(raw json.RawMessage) ([]NodeTaint, error) {
	if len(raw) == 0 {
		return nil, nil
	}

	var out []NodeTaint
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, cerrors.New(cerrors.InvalidArgument, "Invalid value for field 'node_config.taints': must be a list of taints.")
	}

	return out, nil
}

// validateNodeConfigExtra checks the node_config blocks the emulator reads.
func validateNodeConfigExtra(extra map[string]json.RawMessage) error {
	taints, err := parseTaints(extra[taintsKey])
	if err != nil {
		return err
	}

	for _, t := range taints {
		if t.Key == "" {
			return cerrors.New(cerrors.InvalidArgument, "Invalid value for field 'node_config.taints.key': must be set.")
		}

		if _, ok := taintEffects[t.Effect]; !ok {
			return cerrors.Newf(cerrors.InvalidArgument, "Invalid value for field 'node_config.taints.effect': %q.", t.Effect)
		}
	}

	if err := validateEnum(extra[kubeletConfigKey], "cpuManagerPolicy",
		"node_config.kubelet_config.cpu_manager_policy", "", "none", "static"); err != nil {
		return err
	}

	return validateEnum(extra[workloadMetadataKey], "mode", "node_config.workload_metadata_config.mode",
		"", "MODE_UNSPECIFIED", "GCE_METADATA", "GKE_METADATA")
}

// validateEnum checks that the string member key of the block raw, when set, is
// one of allowed.
func validateEnum(raw json.RawMessage, key, field string, allowed ...string) error {
	if len(raw) == 0 {
		return nil
	}

	var block map[string]any
	if err := json.Unmarshal(raw, &block); err != nil {
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid value for field '%s': must be an object.", field)
	}

	v, _ := block[key].(string)
	if indexOf(allowed, v) >= 0 {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument, "Invalid value for field '%s': %q.", field, v)
}

// mergeExtra returns base with every block of over replacing its entry.
func mergeExtra(base, over map[string]json.RawMessage) map[string]json.RawMessage {
	if len(over) == 0 {
		return base
	}

	out := maps.Clone(base)
	if out == nil {
		out = map[string]json.RawMessage{}
	}

	maps.Copy(out, over)

	return out
}
