package gadgets

import (
	"errors"
	"fmt"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/fixcodec"
)

// A message that reads like the answer to an unknown route is still a rule.

func checkPhrases(w http.ResponseWriter, g *gadget) error {
	if len(g.Name) > maxSize {
		fixcodec.WriteError(w, http.StatusBadRequest, "invalid", "a name over 64 characters is not allowed") // want
	}

	if g.Tier == "BASIC" {
		return cerrors.New(cerrors.InvalidArgument, "changing the tier is not allowed for this topic") // want
	}

	if g.Mode == "" {
		return cerrors.New(cerrors.InvalidArgument, "missing required field: method") // want
	}

	if g.Mode != "PUSH" {
		return cerrors.Newf(cerrors.InvalidArgument, "unsupported delivery method %q", g.Mode) // want
	}

	if g.State == "OLD" {
		return unsupportedAction(g.State) // want
	}

	return nil
}

func unsupportedAction(s string) error {
	return cerrors.Newf(cerrors.InvalidArgument, "unsupported action %q", s)
}

// A decoding function holds a rule when it checks what it decoded.

type decoder interface{ DecodeXML(v any) error }

func decodeGadget(d decoder) (*gadget, error) {
	var g gadget
	if err := d.DecodeXML(&g); err != nil {
		return nil, fmt.Errorf("the body is not XML: %w", err)
	}

	if g.Name == "" {
		return nil, errors.New("Name is required") // want
	}

	if len(g.Name) > 5 {
		return nil, fmt.Errorf("a gadget holds at most %d letters", 5) // want
	}

	return &g, nil
}

func parseQuery(r *http.Request) (string, error) {
	v := r.URL.Query().Get("kind")
	if v == "" {
		return "", errors.New("kind is required") // want
	}

	return v, nil
}
