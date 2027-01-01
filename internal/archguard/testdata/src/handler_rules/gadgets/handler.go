package gadgets

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/fixcodec"
	"github.com/stackshy/cloudemu/v2/services/gadgets/driver"
)

// Everything in this file is translation: decode, call the driver, encode.

type Handler struct {
	db     driver.Gadgets
	byName map[string]*gadget
	routes map[string]http.HandlerFunc
}

type gadget struct {
	Name, Tier, State, Mode string
	Size                    int
}

var errSyntax = errors.New("bad filter")

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	project, name, ok := parsePath(r.URL.Path)
	if !ok {
		fixcodec.WriteError(w, http.StatusBadRequest, "invalid", "bad resource name")
		return
	}

	if name == "" {
		h.list(w, r, project)
		return
	}

	switch r.Method {
	case http.MethodGet:
		h.get(w, r, name)
	case http.MethodPost:
		h.create(w, r, name)
	default:
		fixcodec.WriteError(w, http.StatusMethodNotAllowed, "invalid", "no")
	}
}

func (h *Handler) action(w http.ResponseWriter, r *http.Request, verb, name string) {
	switch verb {
	case "start":
		h.get(w, r, name)
	default:
		fixcodec.WriteError(w, http.StatusNotFound, "notFound", verb)
	}
}

func (h *Handler) target(w http.ResponseWriter, r *http.Request, op string) {
	run, ok := h.routes[op]
	if !ok {
		fixcodec.WriteError(w, http.StatusBadRequest, "ValidationException", op)
		return
	}

	run(w, r)
}

func (h *Handler) tail(w http.ResponseWriter, r *http.Request, kind string) {
	if kind == "gadgets" {
		h.get(w, r, kind)
		return
	}

	fixcodec.WriteError(w, http.StatusNotFound, "notFound", kind)
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request, project string) {
	if r.Method != http.MethodGet {
		fixcodec.WriteError(w, http.StatusNotFound, "notFound", project)
		return
	}

	fixcodec.WriteError(w, http.StatusNotImplemented, "InvalidRequest", "unsupported")
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request, name string) {
	var in gadget
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		fixcodec.WriteError(w, http.StatusBadRequest, "parseError", "the body is not JSON")
		return
	}

	in.Name = name
	if in.Tier == "" {
		in.Tier = r.Header.Get("X-Tier")
	}

	if err := h.db.Create(r.Context(), in); err != nil {
		writeErr(w, err)
	}
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request, name string) {
	g, err := h.db.Get(r.Context(), name)
	if cerrors.IsNotFound(err) {
		fixcodec.WriteError(w, http.StatusNotFound, "notFound", "gadget "+name+" not found")
		return
	}

	_ = json.NewEncoder(w).Encode(g)
}

// writeErr maps what the driver returned.
func writeErr(w http.ResponseWriter, err error) {
	switch {
	case cerrors.IsAlreadyExists(err):
		fixcodec.WriteError(w, http.StatusConflict, "alreadyExists", "the gadget exists")
	case errors.Is(err, driver.ErrStopped):
		fixcodec.WriteConflict(w, "stopped")
	default:
		fixcodec.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
	}
}

func statusCode(err error) *gadgetError {
	switch cerrors.GetCode(err) {
	case cerrors.NotFound:
		return &gadgetError{code: "NOT_FOUND", msg: "gone"}
	default:
		return &gadgetError{code: "INTERNAL", msg: err.Error()}
	}
}

func parsePath(p string) (project, name string, ok bool) {
	project, name, ok = strings.Cut(strings.TrimPrefix(p, "/v1/projects/"), "/gadgets/")

	return project, name, ok
}

func decodeColor(b []byte) (string, error) {
	if len(b) == 0 {
		return "", errSyntax
	}

	return string(b), nil
}

func decodeLabel(v any) (string, error) {
	s, ok := v.(string)
	if !ok {
		return "", cerrors.New(cerrors.InvalidArgument, "labels must be strings")
	}

	return s, nil
}

// A page token holds an offset, so a negative one is as unreadable as a word.
func decodePageToken(tok string) (int, error) {
	n, err := strconv.Atoi(tok)
	if err != nil || n < 0 {
		return 0, cerrors.Newf(cerrors.InvalidArgument, "page_token: invalid value %q", tok)
	}

	return n, nil
}

// filterParser reports syntax errors of the filter language.
type filterParser struct{ toks []string }

func (p *filterParser) next() (string, error) {
	if len(p.toks) == 0 {
		return "", fmt.Errorf("%w: unexpected end", errSyntax)
	}

	return p.toks[0], nil
}
