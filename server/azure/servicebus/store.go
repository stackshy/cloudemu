package servicebus

import (
	"context"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// ensureStore creates an entity's backing message store and returns its URL. A
// store of that name can already exist when a snapshot taken before namespaces
// were persisted is restored: the entity then takes over the store, with its
// messages, and applies its own settings to it.
func (h *Handler) ensureStore(ctx context.Context, cfg *mqdriver.QueueConfig) (string, error) {
	info, err := h.mq.CreateQueue(ctx, *cfg)
	if err == nil {
		return info.URL, nil
	}

	if !cerrors.IsAlreadyExists(err) {
		return "", err
	}

	stores, listErr := h.mq.ListQueues(ctx, cfg.Name)
	if listErr != nil {
		return "", listErr
	}

	for i := range stores {
		if stores[i].Name == cfg.Name {
			return stores[i].URL, h.mq.SetQueueAttributes(ctx, stores[i].URL, storeSettings(cfg))
		}
	}

	return "", err
}

// ensureEntityStores provides the message store of a queue or subscription and
// that of its $DeadLetterQueue, which shares the entity's lock duration.
func (h *Handler) ensureEntityStores(ctx context.Context, cfg *mqdriver.QueueConfig, maxDelivery int) (url, dlqURL string, err error) {
	dlqURL, err = h.ensureStore(ctx, &mqdriver.QueueConfig{
		Name: cfg.Name + "/" + dlqSuffix, VisibilityTimeout: cfg.VisibilityTimeout,
	})
	if err != nil {
		return "", "", err
	}

	cfg.DeadLetterQueue = &mqdriver.DeadLetterConfig{TargetQueueURL: dlqURL, MaxReceiveCount: maxDelivery}

	url, err = h.ensureStore(ctx, cfg)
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
