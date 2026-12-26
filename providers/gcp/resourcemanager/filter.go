package resourcemanager

import (
	"strings"

	"github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
)

// The filter keys matchTerms knows, besides labels.{key}.
const (
	keyID     = "id"
	keyName   = "name"
	keyParent = "parent"
)

// matchTerms applies list filter terms (key:value, ANDed). Keys are id, name,
// lifecycleState/state, parent.type, parent.id and labels.{key}; a bare word
// matches the id or name.
func matchTerms(p *driver.Project, terms []string) bool {
	for _, t := range terms {
		k, v, ok := strings.Cut(t, ":")
		if !ok {
			k, v = "", t
		}

		if !matchTerm(p, strings.ToLower(k), strings.Trim(v, `"`)) {
			return false
		}
	}

	return true
}

func matchTerm(p *driver.Project, k, v string) bool {
	switch {
	case k == "":
		return globMatch(p.ID, v) || globMatch(p.Name, v)
	case strings.HasPrefix(k, "labels."):
		got, ok := p.Labels[strings.TrimPrefix(k, "labels.")]
		return ok && globMatch(got, v)
	case strings.HasPrefix(k, keyParent):
		return matchParent(p.Parent, k, v)
	}

	return matchField(p, k, v)
}

// matchField handles the plain id, name and state terms.
func matchField(p *driver.Project, k, v string) bool {
	switch k {
	case keyID:
		return globMatch(p.ID, v)
	case keyName, "displayname":
		return globMatch(p.Name, v)
	case "lifecyclestate", "state":
		return strings.EqualFold(p.State, v)
	}

	return false
}

// matchParent handles parent, parent.type and parent.id terms.
func matchParent(par *driver.ResourceID, k, v string) bool {
	if par == nil {
		return false
	}

	switch k {
	case keyParent + ".type":
		return par.Type == v
	case keyParent + ".id":
		return par.ID == v
	case keyParent:
		return par.Type+"s/"+par.ID == v
	}

	return false
}

// globMatch is a case-insensitive match where a trailing '*' is a prefix wildcard.
func globMatch(got, want string) bool {
	got, want = strings.ToLower(got), strings.ToLower(want)
	if pre, ok := strings.CutSuffix(want, "*"); ok {
		return strings.HasPrefix(got, pre)
	}

	return got == want
}
