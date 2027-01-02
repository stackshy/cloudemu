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
	// ValidateOnlyProto is ValidateOnly under its proto field name. ProtoJSON
	// parsers accept both names, and the Firebase Admin SDKs send this one.
	ValidateOnlyProto bool `json:"validate_only,omitempty"`
}

type fcmMessage struct {
	FID          string            `json:"fid,omitempty"`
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

// sendMessage maps messages:send to the GCPMessages operation for this request.
func (h *Handler) sendMessage(w http.ResponseWriter, r *http.Request, rt route) {
	var body sendMessageRequest
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	x, ok := h.notif.(notifdriver.GCPMessages)
	if !ok {
		gcprest.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "the notification driver does not send FCM messages"))
		return
	}

	msg := body.driverMessage()

	if msg.ValidateOnly && body.Message.fitsTargetCheck() {
		if err := x.CheckMessageTarget(r.Context(), msg.Token, msg.Topic, msg.Condition); err != nil {
			gcprest.WriteCErr(w, err)
			return
		}

		gcprest.WriteJSON(w, http.StatusOK, messageResponse{
			Name: "projects/" + rt.project + "/messages/" + notifdriver.GCPDryRunMessageID,
		})
		return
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

// fitsTargetCheck reports whether CheckMessageTarget can carry the whole
// request. FIDs and payloads need SendMessage even for a dry run.
func (m *fcmMessage) fitsTargetCheck() bool {
	return m != nil && m.FID == "" && m.Data == nil && m.Android == nil && m.Notification == nil
}

func (body *sendMessageRequest) driverMessage() notifdriver.GCPMessage {
	msg := body.Message
	if msg == nil {
		return notifdriver.GCPMessage{MessageMissing: true}
	}

	in := notifdriver.GCPMessage{
		FID:          msg.FID,
		Token:        msg.Token,
		Topic:        msg.Topic,
		Condition:    msg.Condition,
		Data:         msg.Data,
		ValidateOnly: body.ValidateOnly || body.ValidateOnlyProto,
	}

	if n := msg.Notification; n != nil {
		in.Title, in.Body = n.Title, n.Body
	}

	if msg.Android != nil {
		in.AndroidData = msg.Android.Data
	}

	return in
}
