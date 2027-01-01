package scim

import (
	"encoding/json"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

type patchRequest struct {
	Operations []patchOperation `json:"Operations"`
}

type patchOperation struct {
	Op    string          `json:"op"`
	Path  string          `json:"path"`
	Value json.RawMessage `json:"value"`
}

func (h *Handler) patch(w http.ResponseWriter, r *http.Request, kind driver.PrincipalKind, id string) {
	var in patchRequest
	if !decode(w, r, &in) {
		return
	}

	var changes []driver.PrincipalChange

	for _, op := range in.Operations {
		more, ok := op.changes()
		if !ok {
			writeErr(w, cerrors.New(cerrors.InvalidArgument, "unsupported patch operation: "+op.Op+" "+op.Path))

			return
		}

		changes = append(changes, more...)
	}

	ctx := r.Context()
	p, err := h.dp.PatchPrincipal(ctx, scope.DataPlaneID(ctx), kind, id, changes)
	databricks.Reply(w, p, err, viewPrincipal)
}

// valueFilter is a path that names one value: members[value eq "123"].
func valueFilter() *regexp.Regexp {
	return regexp.MustCompile(`(?i)^([a-z]+)\[\s*value\s+eq\s+"([^"]*)"\s*\]$`)
}

// changes returns the attribute changes of an operation. Without a path the
// value is an object of attributes.
func (op *patchOperation) changes() (out []driver.PrincipalChange, ok bool) {
	verb := driver.PrincipalOp(strings.ToLower(op.Op))
	if verb != driver.PrincipalAdd && verb != driver.PrincipalRemove && verb != driver.PrincipalReplace {
		return nil, false
	}

	if m := valueFilter().FindStringSubmatch(op.Path); m != nil {
		return []driver.PrincipalChange{{Op: verb, Attribute: m[1], Values: []driver.PrincipalValue{{Value: m[2]}}}}, true
	}

	if op.Path != "" {
		return attributeChanges(verb, op.Path, op.Value)
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(op.Value, &fields); err != nil {
		return nil, false
	}

	for _, attribute := range slices.Sorted(maps.Keys(fields)) {
		more, ok := attributeChanges(verb, attribute, fields[attribute])
		if !ok {
			return nil, false
		}

		out = append(out, more...)
	}

	return out, true
}

// attributeChanges reads a value that is a list, one entry, or a plain text,
// number or boolean.
func attributeChanges(verb driver.PrincipalOp, attribute string, raw json.RawMessage) ([]driver.PrincipalChange, bool) {
	change := driver.PrincipalChange{Op: verb, Attribute: attribute}

	text := strings.TrimSpace(string(raw))
	if text == "" || text == "null" {
		return []driver.PrincipalChange{change}, verb == driver.PrincipalRemove
	}

	if text[0] == '{' && strings.EqualFold(attribute, "name") {
		return nameChanges(verb, raw)
	}

	if err := readValue(&change, text); err != nil {
		return nil, false
	}

	return []driver.PrincipalChange{change}, true
}

func nameChanges(verb driver.PrincipalOp, raw json.RawMessage) ([]driver.PrincipalChange, bool) {
	var n name
	if err := json.Unmarshal(raw, &n); err != nil {
		return nil, false
	}

	return []driver.PrincipalChange{
		{Op: verb, Attribute: "name.givenName", Text: n.GivenName},
		{Op: verb, Attribute: "name.familyName", Text: n.FamilyName},
	}, true
}

// readValue stores the JSON value text, which is not empty, in change.
func readValue(change *driver.PrincipalChange, text string) error {
	switch text[0] {
	case '[':
		var list []complexValue
		if err := json.Unmarshal([]byte(text), &list); err != nil {
			return err
		}

		change.Values = values(list)
	case '{':
		var one complexValue
		if err := json.Unmarshal([]byte(text), &one); err != nil {
			return err
		}

		change.Values = values([]complexValue{one})
	case '"':
		return json.Unmarshal([]byte(text), &change.Text)
	default:
		change.Text = text
	}

	return nil
}
