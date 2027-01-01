package gadgets

import (
	"context"
	"encoding/json"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/fixcodec"
	"github.com/stackshy/cloudemu/v2/services/gadgets/driver"
)

// Everything in this file but the marked lines is translation.

type itemError struct{ Code, Message string }

type batchException struct{ Name, Message string }

func toItemErrors(fs []driver.Failure, op *driver.Operation) ([]itemError, *itemError) {
	out := make([]itemError, 0, len(fs))
	for _, f := range fs {
		out = append(out, itemError{Code: f.Code, Message: f.Message})
	}

	return out, &itemError{Code: op.Code, Message: "failed: " + op.Message}
}

func toExceptions(keys []driver.Key, msg driver.Note) []batchException {
	out := make([]batchException, 0, len(keys))
	for _, k := range keys {
		out = append(out, batchException{Name: k.Name, Message: msg.Text})
	}

	return out
}

func ownError(id string) *itemError {
	if id == "x" {
		return &itemError{Code: "INVALID", Message: "x is taken"} // want
	}

	return nil
}

func (h *Handler) decodes(w http.ResponseWriter, r *http.Request, b []byte) {
	var in gadget
	if e := json.NewDecoder(r.Body).Decode(&in); e != nil {
		fixcodec.WriteError(w, http.StatusBadRequest, "parseError", "not JSON")
		return
	}

	if !json.Valid(b) {
		fixcodec.WriteError(w, http.StatusBadRequest, "parseError", "not JSON")
		return
	}

	if existing := h.byName[in.Name]; existing != nil {
		fixcodec.WriteConflict(w, "taken") // want
	}

	if existing := h.find(in.Name); existing != nil {
		fixcodec.WriteConflict(w, "taken") // want
	}
}

func (h *Handler) find(name string) *gadget { return h.byName[name] }

func (h *Handler) stop(w http.ResponseWriter, r *http.Request, name string) {
	err := h.db.Stop(r.Context(), name)
	if err == nil {
		return
	}

	if !cerrors.IsNotFound(err) {
		fixcodec.WriteError(w, http.StatusInternalServerError, "internal", "stop failed")
		return
	}

	fixcodec.WriteError(w, http.StatusNotFound, "notFound", "no gadget "+name)
}

func (h *Handler) stopped(w http.ResponseWriter, r *http.Request, g *gadget) {
	if err := h.db.Stop(r.Context(), g.Name); err == nil {
		return
	}

	if g.State == "STOPPED" {
		fixcodec.WriteConflict(w, "stopped") // want
	}
}

// tagger has two implementations; one of them always refuses.
type tagger interface {
	labels(ctx context.Context, id string) ([]string, error)
}

type noTags struct{}

func (noTags) labels(context.Context, string) ([]string, error) {
	return nil, cerrors.New(cerrors.InvalidArgument, "no tags here") // want
}

type driverTags struct{ db driver.Gadgets }

func (t driverTags) labels(ctx context.Context, id string) ([]string, error) {
	return t.db.Labels(ctx, id)
}

func readTags(ctx context.Context, t tagger, id string) ([]string, error) {
	got, err := t.labels(ctx, id)
	if err != nil {
		return nil, err
	}

	return got, nil
}

// refuser shares a method name with the driver.
type refuser struct{}

func (refuser) Archive(context.Context, string) error {
	return cerrors.New(cerrors.FailedPrecondition, "archived") // want
}

func (h *Handler) archive(ctx context.Context, name string) error { return h.db.Archive(ctx, name) }

// errorTable says how the errors of the service are written; its callers hand
// it to a codec.
func errorTable(notFound string) wire.Table[fixcodec.Entry] {
	errs := fixcodec.Errors()
	errs.Reasons["InUse"] = fixcodec.Entry{Status: http.StatusConflict, Code: "Conflict"}
	errs.Codes[cerrors.NotFound] = fixcodec.Entry{Status: http.StatusNotFound, Code: notFound}

	return errs
}

func routes() []server.Route {
	return server.WithCodec(fixcodec.DataPlane(errorTable("GadgetNotFound")), nil)
}
