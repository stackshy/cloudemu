// archguard:path server/gcp/gadgets
package gadgets

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/fixcodec"
)

const (
	defaultTier = "STANDARD"
	maxSize     = 64
)

var errSize = errors.New("size is out of range")

type gadgetError struct{ code, msg string }

func (e *gadgetError) Error() string { return e.msg }

// Every function below holds a rule of the service.

func checkSize(n int) error {
	if n < 1 || n > maxSize {
		return cerrors.Newf(cerrors.InvalidArgument, "size must be between 1 and %d", maxSize) // want
	}

	return nil
}

func (h *Handler) parentExists(w http.ResponseWriter, name string) bool {
	if _, ok := h.byName[name]; !ok {
		fixcodec.WriteError(w, http.StatusNotFound, "notFound", "parent "+name+" not found") // want
		return false
	}

	return true
}

func (h *Handler) start(w http.ResponseWriter, g *gadget) {
	if g.State != "STOPPED" {
		fixcodec.WriteConflict(w, "the gadget is not stopped") // want
		return
	}
}

func parseSize(s string) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 { // a range check next to the decode
		return 0, invalidArg("size " + s) // want
	}

	return n, nil
}

func parsePort(s string) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 || n > maxSize { // the upper bound is a rule
		return 0, invalidArg("port " + s) // want
	}

	return n, nil
}

func checkAge(n int) error {
	if n < 0 { // no decode here: the value is already read
		return invalidArg("age must not be negative") // want
	}

	return nil
}

// invalidArg always makes the error: its callers hold the rules.
func invalidArg(msg string) error {
	return cerrors.New(cerrors.InvalidArgument, msg)
}

func checkMode(mode string) error {
	switch mode {
	case "FAST", "SLOW":
		return nil
	default:
		return invalidArg("mode must be FAST or SLOW") // want
	}
}

func validateName(name string) string {
	if len(name) > maxSize {
		return "the name is at most " + strconv.Itoa(maxSize) + " characters" // want
	}

	return ""
}

func (h *Handler) nameRule(w http.ResponseWriter, name string) {
	if msg := validateName(name); msg != "" {
		fixcodec.WriteError(w, 400, "invalid", msg) // want
	}
}

func checkPlain(n int) error {
	if n == 3 {
		return errors.New("three is taken") // want
	}

	if n == 4 {
		return fmt.Errorf("%w: %d", errSize, n) // want
	}

	if n == 5 {
		return errSize // want
	}

	if n == 6 {
		return &gadgetError{code: "INVALID", msg: "six"} // want
	}

	return nil
}

func fillDefaults(g *gadget) {
	if g.Tier == "" { // want
		g.Tier = defaultTier
	}

	if g.Size <= 0 { // want
		g.Size = 10
	}

	g.State = cmp.Or(g.State, "RUNNING")     // want
	g.Mode = orDefault(g.Mode, "FAST")       // want
	g.Name = orDefault(g.Name, g.Tier+"-id") // built from the request
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}

	return v
}
