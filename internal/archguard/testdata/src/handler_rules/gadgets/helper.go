package gadgets

import (
	"net/http"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/fixcodec"
)

// A helper that refuses a wrong argument: each call is a rule, and the first
// refusal in it is theirs.

func requireField(w http.ResponseWriter, name, value string) bool {
	if value == "" {
		fixcodec.WriteError(w, http.StatusBadRequest, "invalid", name+" is required")
		return false
	}

	return true
}

func checkDuration(name string, d, low, high time.Duration) error {
	if d < low {
		return invalidArg(name + " is too short")
	}

	if d > high {
		return invalidArg(name + " is too long") // want
	}

	return nil
}

// checkWindow only passes its arguments on.
func checkWindow(d time.Duration) error {
	return checkDuration("window", d, time.Second, time.Minute)
}

// checkText tests a value it computes from its argument.
func checkText(name, value string, high int) error {
	size := len(value) * 2
	if size > high {
		return invalidArg(name + " is too long")
	}

	return nil
}

// checkParent reads the state of the handler, so the rule stays in it.
func (h *Handler) checkParent(name string) error {
	_, ok := h.byName[name]
	if !ok {
		return invalidArg("no parent " + name) // want
	}

	return nil
}

func (h *Handler) texts(g *gadget) error {
	if err := h.checkParent(g.Name); err != nil {
		return err
	}

	if err := checkText("tier", g.Tier, 9); err != nil { // want
		return err
	}

	return checkText("mode", g.Mode, 9) // want
}

func checkUnused(n int) error {
	if n > maxSize {
		return invalidArg("too many") // want
	}

	return nil
}

func (h *Handler) checkAll(w http.ResponseWriter, g *gadget, lock time.Duration) error {
	if !requireField(w, "tier", g.Tier) || // want
		!requireField(w, "mode", g.Mode) { // want
		return nil
	}

	if err := checkDuration("lock", lock+time.Second, 0, time.Hour); err != nil { // want
		return err
	}

	return checkWindow(lock + time.Second) // want
}

func (h *Handler) closures(w http.ResponseWriter, g *gadget) {
	refuse := func(msg string) {
		fixcodec.WriteError(w, http.StatusBadRequest, "invalid", msg)
	}

	need := func(name, value string) bool {
		if value == "" {
			refuse(name + " is required")
			return false
		}

		return true
	}

	if g.Size > maxSize {
		refuse("too large") // want
	}

	if g.State == "GONE" {
		refuse("gone") // want
	}

	need("tier", g.Tier) // want
	need("mode", g.Mode) // want
}

// create is a route, not a check: its own rule stays where it is written.
func (h *Handler) rename(w http.ResponseWriter, r *http.Request, name string) {
	if len(name) < 3 {
		fixcodec.WriteError(w, http.StatusBadRequest, "invalid", "too short") // want
		return
	}

	h.get(w, r, name)
}

func (h *Handler) renames(w http.ResponseWriter, r *http.Request, g *gadget) {
	h.rename(w, r, g.Name)
	h.rename(w, r, g.Tier)
}

// checkFields reads the fields of one request type: the rules in it are that
// request's.
func checkFields(g *gadget) error {
	if g.Size > maxSize {
		return cerrors.New(cerrors.InvalidArgument, "too large") // want
	}

	return nil
}

func useFields(a, b *gadget) error {
	if err := checkFields(a); err != nil {
		return err
	}

	return checkFields(b)
}
