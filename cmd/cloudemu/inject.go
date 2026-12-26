//go:build unix

package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/admin"
)

// verbList is the subcommand of inject and chaos that prints what is set.
const verbList = "list"

// cloudFlag is the cloud filter: a flag, a query key and a word of a printed line.
const (
	cloudFlag     = "cloud"
	serviceFlag   = "service"
	nativeFlag    = "native"
	operationFlag = "operation"
)

var errInjectUsage = errors.New(`usage: cloudemu inject <subcommand> [--home dir]
  set --code <Code> [filters] [--message text] [--policy always|nth|probabilistic|countdown] [--n N] [--p P]
  list [--json]
  clear [filters]
filters: --cloud aws, --service storage, --native s3, --operation PutObject; set needs at least one of the first three`)

// runInject dispatches the inject set / list / clear subcommands.
func runInject(args []string) error {
	if len(args) == 0 {
		return errInjectUsage
	}

	home, rest := splitHomeFlag(args[1:])

	switch args[0] {
	case "set":
		return injectSet(home, rest)
	case verbList:
		return injectList(home, rest)
	case "clear":
		return injectClear(home, rest)
	default:
		return errInjectUsage
	}
}

// faultFlagSet is a flag set with the filters inject and chaos share.
func faultFlagSet(name string, f *admin.FaultFilter) *flag.FlagSet {
	fs := newFlagSet(name)
	fs.StringVar(&f.Cloud, cloudFlag, "", "")
	fs.StringVar(&f.Service, serviceFlag, "", "")
	fs.StringVar(&f.Native, nativeFlag, "", "")

	return fs
}

// parseFaultFlags parses args, which hold flags only, and adds usage to an
// error.
func parseFaultFlags(fs *flag.FlagSet, args []string, usage error) error {
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("%w\n%w", err, usage)
	}

	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q\n%w", fs.Arg(0), usage)
	}

	return nil
}

func injectSet(home string, args []string) error {
	var rule admin.InjectRule

	fs := faultFlagSet("inject set", &rule.FaultFilter)
	fs.StringVar(&rule.Operation, operationFlag, "", "")
	fs.StringVar(&rule.Code, "code", "", "")
	fs.StringVar(&rule.Message, "message", "", "")
	fs.StringVar(&rule.Policy.Type, "policy", "", "")
	fs.IntVar(&rule.Policy.N, "n", 0, "")
	fs.Float64Var(&rule.Policy.P, "p", 0, "")

	if err := parseFaultFlags(fs, args, errInjectUsage); err != nil {
		return err
	}

	body, err := callFaults(home, http.MethodPost, "inject", rule)
	if err != nil {
		return err
	}

	var set admin.InjectRule
	if err := json.Unmarshal(body, &set); err != nil {
		return err
	}

	fmt.Println(injectLine(&set))

	return nil
}

func injectList(home string, args []string) error {
	return listFaults(home, "inject", args, errInjectUsage, func(body []byte) ([]string, error) {
		var out struct {
			Rules []admin.InjectRule `json:"rules"`
		}

		err := json.Unmarshal(body, &out)

		lines := make([]string, 0, len(out.Rules))
		for i := range out.Rules {
			lines = append(lines, injectLine(&out.Rules[i]))
		}

		return lines, err
	})
}

func injectClear(home string, args []string) error {
	var (
		filter    admin.FaultFilter
		operation string
	)

	fs := faultFlagSet("inject clear", &filter)
	fs.StringVar(&operation, operationFlag, "", "")

	if err := parseFaultFlags(fs, args, errInjectUsage); err != nil {
		return err
	}

	q := url.Values{}

	for k, v := range map[string]string{
		cloudFlag: filter.Cloud, serviceFlag: filter.Service, nativeFlag: filter.Native, operationFlag: operation,
	} {
		if v != "" {
			q.Set(k, v)
		}
	}

	body, err := callFaults(home, http.MethodDelete, "inject?"+q.Encode(), nil)
	if err != nil {
		return err
	}

	var out struct {
		Removed int `json:"removed"`
	}

	if err := json.Unmarshal(body, &out); err != nil {
		return err
	}

	fmt.Printf("removed %d rule(s)\n", out.Removed)

	return nil
}

// injectLine is one rule as `inject set` and `inject list` print it.
func injectLine(r *admin.InjectRule) string {
	line := filterText(r.FaultFilter, r.Operation) + " -> " + r.Code + " (" + r.Policy.Type

	switch {
	case r.Policy.N > 0:
		line += fmt.Sprintf(" n=%d", r.Policy.N)
	case r.Policy.P > 0:
		line += fmt.Sprintf(" p=%g", r.Policy.P)
	}

	return line + "): " + r.Message
}

// filterText names the calls a filter selects.
func filterText(f admin.FaultFilter, operation string) string {
	var out []string

	for _, kv := range [][2]string{{cloudFlag, f.Cloud}, {serviceFlag, f.Service}, {nativeFlag, f.Native}, {operationFlag, operation}} {
		if kv[1] != "" {
			out = append(out, kv[0]+"="+kv[1])
		}
	}

	return strings.Join(out, " ")
}
