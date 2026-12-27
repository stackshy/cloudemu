package gcs

import (
	"context"
	"encoding/json"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// lifecycleRawStore is the optional capability that persists a bucket's
// lifecycle configuration verbatim as GCS JSON, preserving every rule condition
// (numNewerVersions, isLive, createdBefore, matchesStorageClass, …) rather than
// the age-only subset the portable driver.LifecycleConfig can express.
type lifecycleRawStore interface {
	SetLifecycleGCS(ctx context.Context, bucket string, doc []byte) error
	GetLifecycleGCS(ctx context.Context, bucket string) ([]byte, bool, error)
}

// checkLifecycle has the driver check the lifecycle configuration of a bucket
// request, so a bad one is refused before any of the request is applied. A
// driver without GCSRequestChecks only needs one that decodes.
func (h *Handler) checkLifecycle(ctx context.Context, doc json.RawMessage) error {
	if len(doc) == 0 {
		return nil
	}

	if h.checks != nil {
		return h.checks.ValidateLifecycleGCS(ctx, doc)
	}

	_, err := decodeLifecycle(doc)

	return err
}

func decodeLifecycle(doc json.RawMessage) (*bucketLifecycle, error) {
	var lc bucketLifecycle
	if err := json.Unmarshal(doc, &lc); err != nil {
		return nil, cerrors.New(cerrors.InvalidArgument, err.Error())
	}

	return &lc, nil
}

// putLifecycle stores doc for the named bucket. When the backing driver supports
// verbatim lifecycle storage every condition is preserved; otherwise it falls
// back to the age-only portable config so nothing regresses.
func (h *Handler) putLifecycle(ctx context.Context, bucket string, doc json.RawMessage) error {
	if h.lifecycle != nil {
		return h.lifecycle.SetLifecycleGCS(ctx, bucket, doc)
	}

	lc, err := decodeLifecycle(doc)
	if err != nil {
		return err
	}

	return h.bucket.PutLifecycleConfig(ctx, bucket, toLifecycleConfig(lc))
}

// lifecycleView renders the stored lifecycle configuration for a bucket, or nil
// when none is set. It prefers the verbatim capability, falling back to the
// portable config so a lifecycle set through the typed API still surfaces.
func (h *Handler) lifecycleView(ctx context.Context, bucket string) json.RawMessage {
	if h.lifecycle != nil {
		if doc, ok, err := h.lifecycle.GetLifecycleGCS(ctx, bucket); err == nil && ok {
			if lc, decErr := decodeLifecycle(doc); decErr == nil && len(lc.Rule) > 0 {
				return doc
			}
		}
	}

	cfg, err := h.bucket.GetLifecycleConfig(ctx, bucket)
	if err != nil || cfg == nil || len(cfg.Rules) == 0 {
		return nil
	}

	doc, err := json.Marshal(fromLifecycleConfig(cfg))
	if err != nil {
		return nil
	}

	return doc
}

// toLifecycleConfig converts the GCS lifecycle JSON into the driver's rule set,
// the fallback path when the driver lacks verbatim lifecycle storage. Only the
// age-based Delete/SetStorageClass subset survives this projection.
func toLifecycleConfig(lc *bucketLifecycle) storagedriver.LifecycleConfig {
	cfg := storagedriver.LifecycleConfig{Rules: make([]storagedriver.LifecycleRule, 0, len(lc.Rule))}

	for i := range lc.Rule {
		r := &lc.Rule[i]
		rule := storagedriver.LifecycleRule{ID: strconv.Itoa(i), Enabled: true}

		age := 0
		if r.Condition.Age != nil {
			age = *r.Condition.Age
		}

		switch r.Action.Type {
		case "Delete":
			rule.ExpirationDays = age
		case "SetStorageClass":
			rule.TransitionDays = age
			rule.TransitionStorageClass = r.Action.StorageClass
		}

		cfg.Rules = append(cfg.Rules, rule)
	}

	return cfg
}

// fromLifecycleConfig renders the driver's lifecycle rules back into GCS JSON
// (the fallback read path).
func fromLifecycleConfig(cfg *storagedriver.LifecycleConfig) *bucketLifecycle {
	lc := &bucketLifecycle{Rule: make([]lifecycleRule, 0, len(cfg.Rules))}

	for i := range cfg.Rules {
		rule := &cfg.Rules[i]

		switch {
		case rule.TransitionStorageClass != "":
			age := rule.TransitionDays
			lc.Rule = append(lc.Rule, lifecycleRule{
				Action:    lifecycleAction{Type: "SetStorageClass", StorageClass: rule.TransitionStorageClass},
				Condition: lifecycleCondition{Age: &age},
			})
		case rule.ExpirationDays > 0:
			age := rule.ExpirationDays
			lc.Rule = append(lc.Rule, lifecycleRule{
				Action:    lifecycleAction{Type: "Delete"},
				Condition: lifecycleCondition{Age: &age},
			})
		}
	}

	return lc
}
