package admin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	"github.com/stackshy/cloudemu/v2/features/inject"
)

// injectEndpoint lists, adds and removes injected errors.
const injectEndpoint = "inject"

// maxFaultBytes caps the body of an inject or chaos request.
const maxFaultBytes = 1 << 20 // 1 MiB

// The values of InjectPolicy.Type.
const (
	policyAlways        = "always"
	policyNth           = "nth"
	policyProbabilistic = "probabilistic"
	policyCountdown     = "countdown"
)

// errFault is wrapped by every error about a fault request's content.
var errFault = errors.New("invalid request")

// FaultFilter selects provider calls by their labels. Service is the
// capability ("storage"), native the provider's own name for it ("s3").
type FaultFilter struct {
	Cloud   string `json:"cloud,omitempty"`
	Service string `json:"service,omitempty"`
	Native  string `json:"native,omitempty"`
}

// check refuses a filter that selects every call, and a cloud no provider
// has, which would never match.
func (f FaultFilter) check() error {
	if f == (FaultFilter{}) {
		return fmt.Errorf("%w: name at least one of cloud, service and native", errFault)
	}

	if f.Cloud != "" && !slices.Contains(faultClouds(), f.Cloud) {
		return fmt.Errorf("%w: unknown cloud %q, want one of %s", errFault, f.Cloud, strings.Join(faultClouds(), ", "))
	}

	return nil
}

// faultClouds are the cloud labels of the emulated APIs.
func faultClouds() []string {
	return []string{"aws", "azure", "gcp", "oci", "openshift", "kubernetes"}
}

// InjectRule is an injected error on the wire: which calls fail, with what,
// and when.
type InjectRule struct {
	FaultFilter
	Operation string       `json:"operation,omitempty"`
	Code      string       `json:"code"`
	Message   string       `json:"message,omitempty"`
	Policy    InjectPolicy `json:"policy"`
}

// InjectPolicy says which of the selected calls fail: always, every nth,
// each with probability p, or the first n (countdown).
type InjectPolicy struct {
	Type string  `json:"type"`
	N    int     `json:"n,omitempty"`
	P    float64 `json:"p,omitempty"`
}

// SetFaults serves the inject and chaos endpoints on the interceptors the
// providers were built with. Without them both endpoints are unknown. Call it
// before serving.
func (c *Control) SetFaults(injector *inject.Injector, engine *chaos.Engine) {
	c.injector, c.chaos = injector, engine
}

func (c *Control) serveInject(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		c.addInjectRule(w, r)
	case http.MethodGet:
		entries := c.injector.Rules()
		rules := make([]InjectRule, 0, len(entries))

		for i := range entries {
			rules = append(rules, injectRuleOf(&entries[i]))
		}

		writeJSON(w, http.StatusOK, map[string]any{"rules": rules})
	case http.MethodDelete:
		filter, err := ruleFilter(r.URL.RawQuery)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{errorKey: err.Error()})

			return
		}

		writeJSON(w, http.StatusOK, map[string]int{"removed": c.injector.RemoveMatching(filter)})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{errorKey: "inject requires GET, POST or DELETE"})
	}
}

func (c *Control) addInjectRule(w http.ResponseWriter, r *http.Request) {
	rule, err := decodeInjectRule(r.Body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{errorKey: err.Error()})

		return
	}

	c.injector.Set(rule.Rule, rule.Err, rule.Policy)
	writeJSON(w, http.StatusOK, injectRuleOf(&rule))
}

// decodeInjectRule reads and checks a rule. No policy means every call fails.
func decodeInjectRule(body io.Reader) (inject.Entry, error) {
	var in InjectRule
	if err := decodeFault(body, &in); err != nil {
		return inject.Entry{}, err
	}

	if err := in.check(); err != nil {
		return inject.Entry{}, err
	}

	code, ok := cerrors.ParseCode(in.Code)
	if !ok {
		names := make([]string, 0, len(cerrors.Codes()))
		for _, c := range cerrors.Codes() {
			names = append(names, c.String())
		}

		return inject.Entry{}, fmt.Errorf("%w: unknown code %q, want one of %s", errFault, in.Code, strings.Join(names, ", "))
	}

	policy, err := in.Policy.build()
	if err != nil {
		return inject.Entry{}, err
	}

	if in.Message == "" {
		in.Message = "injected " + in.Code
	}

	return inject.Entry{
		Rule:   inject.Rule{Cloud: in.Cloud, Service: in.Service, Native: in.Native, Operation: in.Operation},
		Err:    cerrors.New(code, in.Message),
		Policy: policy,
	}, nil
}

func (p InjectPolicy) build() (inject.Policy, error) {
	switch p.Type {
	case "", policyAlways:
		return inject.Always{}, nil
	case policyNth, policyCountdown:
		if p.N < 1 {
			return nil, fmt.Errorf("%w: policy %s needs n of 1 or more", errFault, p.Type)
		}

		if p.Type == policyNth {
			return inject.NewNthCall(p.N), nil
		}

		return inject.NewCountdown(p.N), nil
	case policyProbabilistic:
		if p.P <= 0 || p.P > 1 {
			return nil, fmt.Errorf("%w: policy %s needs p above 0 and at most 1", errFault, p.Type)
		}

		return inject.NewProbabilistic(p.P), nil
	}

	return nil, fmt.Errorf("%w: unknown policy type %q, want one of %s", errFault, p.Type,
		strings.Join([]string{policyAlways, policyNth, policyProbabilistic, policyCountdown}, ", "))
}

// injectRuleOf is the wire form of what is set. The n of a countdown is the
// number of calls it still fails.
func injectRuleOf(e *inject.Entry) InjectRule {
	out := InjectRule{
		FaultFilter: FaultFilter{Cloud: e.Rule.Cloud, Service: e.Rule.Service, Native: e.Rule.Native},
		Operation:   e.Rule.Operation,
		Code:        cerrors.GetCode(e.Err).String(),
		Message:     cerrors.Message(e.Err),
	}

	switch p := e.Policy.(type) {
	case inject.Always:
		out.Policy.Type = policyAlways
	case *inject.NthCall:
		out.Policy = InjectPolicy{Type: policyNth, N: p.N}
	case *inject.Probabilistic:
		out.Policy = InjectPolicy{Type: policyProbabilistic, P: p.Probability}
	case *inject.Countdown:
		out.Policy = InjectPolicy{Type: policyCountdown, N: p.Remaining()}
	}

	return out
}

// ruleFilter reads the query of a DELETE. A parameter it does not know is an
// error: ignoring a mistyped one would remove more rules than asked.
func ruleFilter(rawQuery string) (inject.Rule, error) {
	q, err := url.ParseQuery(rawQuery)
	if err != nil {
		return inject.Rule{}, fmt.Errorf("%w: %w", errFault, err)
	}

	var rule inject.Rule

	fields := map[string]*string{
		"cloud": &rule.Cloud, "service": &rule.Service, "native": &rule.Native, "operation": &rule.Operation,
	}

	for k, v := range q {
		f, ok := fields[k]
		if !ok || len(v) != 1 || v[0] == "" {
			return inject.Rule{}, fmt.Errorf("%w: %s=%s: delete takes cloud, service, native and operation, each once and not empty",
				errFault, k, strings.Join(v, ","))
		}

		*f = v[0]
	}

	return rule, nil
}

// decodeFault reads one JSON object of known fields from body into v.
func decodeFault(body io.Reader, v any) error {
	b, err := io.ReadAll(io.LimitReader(body, maxFaultBytes+1))
	if err != nil {
		return fmt.Errorf("%w: read body: %w", errFault, err)
	}

	if len(b) > maxFaultBytes {
		return fmt.Errorf("%w: the body exceeds 1 MiB", errFault)
	}

	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()

	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%w: %w", errFault, err)
	}

	if dec.More() {
		return fmt.Errorf("%w: more than one JSON value", errFault)
	}

	return nil
}
