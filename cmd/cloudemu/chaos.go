//go:build unix

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/stackshy/cloudemu/v2/server/admin"
)

var (
	errChaosUsage = errors.New(`usage: cloudemu chaos <subcommand> [--home dir]
  apply --scenario outage|latency|failure|throttle --duration 30s <filters> [--latency 200ms] [--rate 0.5] [--rps 5]
  list [--json]
  stop [id]
filters: --cloud gcp, --service storage, --native gcs, --operation PutObject; apply needs at least one of the first three`)

	// errFaultServer is an inject or chaos request the server refused.
	errFaultServer = errors.New("the server refused the request")
)

// runChaos dispatches the chaos apply / list / stop subcommands.
func runChaos(args []string) error {
	if len(args) == 0 {
		return errChaosUsage
	}

	home, rest := splitHomeFlag(args[1:])

	switch args[0] {
	case "apply":
		return chaosApply(home, rest)
	case verbList:
		return chaosList(home, rest)
	case "stop":
		return chaosStop(home, rest)
	default:
		return errChaosUsage
	}
}

func chaosApply(home string, args []string) error {
	var s admin.ChaosScenario

	fs := faultFlagSet("chaos apply", &s.FaultFilter)
	fs.StringVar(&s.Operation, operationFlag, "", "")
	fs.StringVar(&s.Scenario, "scenario", "", "")
	fs.StringVar(&s.Duration, "duration", "", "")
	fs.StringVar(&s.Latency, "latency", "", "")
	fs.Float64Var(&s.Rate, "rate", 0, "")
	fs.IntVar(&s.RPS, "rps", 0, "")

	if err := parseFaultFlags(fs, args, errChaosUsage); err != nil {
		return err
	}

	body, err := callFaults(home, http.MethodPost, "chaos", s)
	if err != nil {
		return err
	}

	var applied admin.ChaosScenario
	if err := json.Unmarshal(body, &applied); err != nil {
		return err
	}

	fmt.Println(chaosLine(&applied))

	return nil
}

func chaosList(home string, args []string) error {
	return listFaults(home, "chaos", args, errChaosUsage, func(body []byte) ([]string, error) {
		var out struct {
			Scenarios []admin.ChaosScenario `json:"scenarios"`
		}

		err := json.Unmarshal(body, &out)

		lines := make([]string, 0, len(out.Scenarios))
		for i := range out.Scenarios {
			lines = append(lines, chaosLine(&out.Scenarios[i]))
		}

		return lines, err
	})
}

// chaosStop stops the scenario with the given id, or all of them.
func chaosStop(home string, args []string) error {
	path := "chaos"

	switch len(args) {
	case 0:
	case 1:
		path += "/" + url.PathEscape(args[0])
	default:
		return errChaosUsage
	}

	if _, err := callFaults(home, http.MethodDelete, path, nil); err != nil {
		return err
	}

	fmt.Println("stopped")

	return nil
}

// chaosLine is one scenario as `chaos apply` and `chaos list` print it.
func chaosLine(s *admin.ChaosScenario) string {
	line := s.ID + ": " + s.Scenario

	switch {
	case s.Latency != "":
		line += " " + s.Latency
	case s.Rate > 0:
		line += fmt.Sprintf(" rate=%g", s.Rate)
	case s.RPS > 0:
		line += fmt.Sprintf(" rps=%d", s.RPS)
	}

	return line + " on " + filterText(s.FaultFilter, s.Operation) + " until " + s.Expires
}

// newFlagSet prints nothing itself: its errors reach the user through main.
func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	return fs
}

// listFaults prints what GET /_cloudemu/<endpoint> returns, as is with --json
// or one line per entry.
func listFaults(home, endpoint string, args []string, usage error, lines func(body []byte) ([]string, error)) error {
	fs := newFlagSet(endpoint + " list")
	jsonOut := fs.Bool("json", false, "")

	if err := parseFaultFlags(fs, args, usage); err != nil {
		return err
	}

	body, err := callFaults(home, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}

	if *jsonOut {
		fmt.Println(string(bytes.TrimSpace(body)))

		return nil
	}

	out, err := lines(body)
	if err != nil {
		return err
	}

	if len(out) == 0 {
		fmt.Println("none")
	}

	for _, l := range out {
		fmt.Println(l)
	}

	return nil
}

// callFaults sends in as JSON to /_cloudemu/<path> of the running server and
// returns the body of a 200 answer.
func callFaults(home, method, path string, in any) ([]byte, error) {
	dir, err := runDir(home)
	if err != nil {
		return nil, err
	}

	api, err := newAdminAPI(dir)
	if err != nil {
		return nil, err
	}

	var (
		body        io.Reader
		contentType string
	)

	if in != nil {
		b, marshalErr := json.Marshal(in)
		if marshalErr != nil {
			return nil, marshalErr
		}

		body, contentType = bytes.NewReader(b), jsonContentType
	}

	status, b, err := api.do(method, path, body, contentType)
	if err != nil {
		return nil, err
	}

	if status != http.StatusOK {
		return nil, fmt.Errorf("%w: %s", errFaultServer, serverErrMsg(b, fmt.Sprintf("%d %s", status, http.StatusText(status))))
	}

	return b, nil
}
