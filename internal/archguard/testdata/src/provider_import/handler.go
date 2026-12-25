// archguard:path server/aws/sqs/handler.go
package sqs

import (
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"

	sqsmock "github.com/stackshy/cloudemu/v2/providers/aws/sqs" // want
)

type Handler struct{ mq driver.MessageQueue }

func (h *Handler) purge() {
	if m, ok := h.mq.(*sqsmock.Mock); ok { // want
		_ = m
	}

	switch h.mq.(type) { // want
	case *sqsmock.Mock:
	}

	if _, ok := h.mq.(driver.MessageQueue); ok {
		return
	}

	switch h.mq.(type) {
	case driver.MessageQueue:
	}
}
