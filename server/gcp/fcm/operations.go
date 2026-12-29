package fcm

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	notifdriver "github.com/stackshy/cloudemu/v2/services/notification/driver"
)

// sendMessageRequest is the FCM messages:send request body. Only the fields the
// notification driver can carry are modeled; the rest are ignored.
type sendMessageRequest struct {
	Message      *fcmMessage `json:"message"`
	ValidateOnly bool        `json:"validateOnly,omitempty"`
}

type fcmMessage struct {
	Topic        string            `json:"topic,omitempty"`
	Token        string            `json:"token,omitempty"`
	Condition    string            `json:"condition,omitempty"`
	Data         map[string]string `json:"data,omitempty"`
	Notification *fcmNotification  `json:"notification,omitempty"`
}

type fcmNotification struct {
	Title string `json:"title,omitempty"`
	Body  string `json:"body,omitempty"`
}

// messageResponse is the FCM messages:send response: the resource name of the
// sent message. The SDK reads this into Message.Name.
type messageResponse struct {
	Name string `json:"name"`
}

// sendMessage maps messages:send to GCPMessages.SendMessage.
func (h *Handler) sendMessage(w http.ResponseWriter, r *http.Request, rt route) {
	var body sendMessageRequest
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	if body.Message == nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "message is required"))
		return
	}

	x, ok := h.notif.(notifdriver.GCPMessages)
	if !ok {
		gcprest.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "the notification driver does not send FCM messages"))
		return
	}

	if err := x.CheckMessageTarget(r.Context(), body.Message.Token, body.Message.Topic, body.Message.Condition); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if body.ValidateOnly {
		// Dry run: only check the request. Real FCM returns a made-up message name.
		gcprest.WriteJSON(w, http.StatusOK, messageResponse{
			Name: "projects/" + rt.project + "/messages/fake_message_id",
		})
		return
	}

	msg := notifdriver.GCPMessage{
		Token: body.Message.Token, Topic: body.Message.Topic, Condition: body.Message.Condition, Data: body.Message.Data,
	}

	if n := body.Message.Notification; n != nil {
		msg.Title, msg.Body = n.Title, n.Body
	}

	out, err := x.SendMessage(r.Context(), msg)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, messageResponse{
		Name: "projects/" + rt.project + "/messages/" + out.MessageID,
	})
}
