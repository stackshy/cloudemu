package fcm

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	notifdriver "github.com/stackshy/cloudemu/v2/services/notification/driver"
)

// sendMessageRequest is the FCM messages:send request body. Only the fields the
// notification driver can carry are modeled; the rest are ignored.
type sendMessageRequest struct {
	Message      *fcmMessage `json:"message"`
	ValidateOnly bool        `json:"validateOnly,omitempty"`
	// ValidateOnlyProto is ValidateOnly under its proto field name. ProtoJSON
	// parsers accept both names, and the Firebase Admin SDKs send this one.
	ValidateOnlyProto bool `json:"validate_only,omitempty"`
}

type fcmMessage struct {
	Fid          string            `json:"fid,omitempty"`
	Topic        string            `json:"topic,omitempty"`
	Token        string            `json:"token,omitempty"`
	Condition    string            `json:"condition,omitempty"`
	Data         map[string]string `json:"data,omitempty"`
	Notification *fcmNotification  `json:"notification,omitempty"`
	Android      *fcmAndroid       `json:"android,omitempty"`
}

type fcmAndroid struct {
	Data map[string]string `json:"data,omitempty"`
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

// sendMessage maps messages:send to Notification.Publish. The driver checks the
// message, creates the target topic on first send and handles a dry run.
func (h *Handler) sendMessage(w http.ResponseWriter, r *http.Request, rt route) {
	var body sendMessageRequest
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	if body.Message == nil {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "message is required")
		return
	}

	out, err := h.notif.Publish(r.Context(), publishInput(&body))
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, messageResponse{
		Name: "projects/" + rt.project + "/messages/" + out.MessageID,
	})
}

// publishInput translates a messages:send body to the driver's input.
func publishInput(body *sendMessageRequest) notifdriver.PublishInput {
	msg := body.Message

	in := notifdriver.PublishInput{
		Attributes: msg.Data,
		FCM: &notifdriver.FCMMessage{
			FID:          msg.Fid,
			Token:        msg.Token,
			Topic:        msg.Topic,
			Condition:    msg.Condition,
			ValidateOnly: body.ValidateOnly || body.ValidateOnlyProto,
		},
	}

	if msg.Notification != nil {
		in.Subject = msg.Notification.Title
		in.Message = msg.Notification.Body
	}

	if msg.Android != nil {
		in.FCM.AndroidData = msg.Android.Data
	}

	return in
}
