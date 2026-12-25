package servicebus

import (
	"context"
	"time"

	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// createStore creates an entity's backing message store and returns its URL.
func (h *Handler) createStore(ctx context.Context, cfg *mqdriver.QueueConfig) (string, error) {
	info, err := h.mq.CreateQueue(ctx, *cfg)
	if err != nil {
		return "", err
	}

	return info.URL, nil
}

// createEntityStores creates the message store of a queue or subscription and
// that of its $DeadLetterQueue, which shares the entity's lock duration.
func (h *Handler) createEntityStores(ctx context.Context, cfg *mqdriver.QueueConfig, maxDelivery int) (url, dlqURL string, err error) {
	dlqURL, err = h.createStore(ctx, &mqdriver.QueueConfig{
		Name: cfg.Name + "/" + dlqSuffix, VisibilityTimeout: cfg.VisibilityTimeout,
	})
	if err != nil {
		return "", "", err
	}

	cfg.DeadLetterQueue = &mqdriver.DeadLetterConfig{TargetQueueURL: dlqURL, MaxReceiveCount: maxDelivery}

	url, err = h.createStore(ctx, cfg)
	if err != nil {
		return "", "", err
	}

	return url, dlqURL, nil
}

// updateEntityStores carries an entity's changed settings to its stores, so
// that, for example, a lower maxDeliveryCount dead-letters at the new limit.
func (h *Handler) updateEntityStores(ctx context.Context, url, dlqURL string, cfg *mqdriver.QueueConfig, maxDelivery int) error {
	cfg.DeadLetterQueue = &mqdriver.DeadLetterConfig{TargetQueueURL: dlqURL, MaxReceiveCount: maxDelivery}

	if err := h.mq.SetQueueAttributes(ctx, url, storeSettings(cfg)); err != nil {
		return err
	}

	return h.mq.SetQueueAttributes(ctx, dlqURL, map[string]int{attrVisibilityTimeout: cfg.VisibilityTimeout})
}

const (
	attrVisibilityTimeout = "VisibilityTimeout"
	propRequiresSession   = "RequiresSession"
	propRequiresDupDetect = "RequiresDuplicateDetection"
)

// storeSettings is a store's configuration in the int-only form
// SetQueueAttributes takes.
func storeSettings(cfg *mqdriver.QueueConfig) map[string]int {
	out := map[string]int{
		attrVisibilityTimeout:      cfg.VisibilityTimeout,
		"DeadLetterOnExpiration":   boolToInt(cfg.DeadLetterOnExpiration),
		propRequiresSession:        boolToInt(cfg.RequiresSession),
		propRequiresDupDetect:      boolToInt(cfg.RequiresDuplicateDetection),
		"DuplicateDetectionWindow": int(cfg.DuplicateDetectionWindow / time.Second),
	}

	if cfg.DeadLetterQueue != nil {
		out["MaxDeliveryCount"] = cfg.DeadLetterQueue.MaxReceiveCount
	}

	return out
}
