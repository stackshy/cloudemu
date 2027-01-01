package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"slices"

	"github.com/stackshy/cloudemu/v2/server/serveflags"
)

// Provider names, as the endpoints file keys them and the --<name>-port flags
// spell them.
const (
	provAWS        = "aws"
	provAzure      = "azure"
	provGCP        = "gcp"
	provOCI        = "oci"
	provKubernetes = "kubernetes"
)

// The labels of the ports in the report.
const (
	labelAWS        = "AWS"
	labelAzure      = "Azure"
	labelGCP        = "GCP"
	labelKubernetes = "Kubernetes"
	labelOCI        = "OCI"
	labelGCPGRPC    = "GCP gRPC"
)

// errPreflightBlocker is returned when a required port is in use, so runDoctor
// exits non-zero after printing the report.
var errPreflightBlocker = errors.New("preflight found a blocker (see above)")

// Status markers for the doctor report. ASCII-only so they render the same on
// every platform (this command is deliberately not Unix-tagged).
const (
	markPass = "[ ok ]"
	markWarn = "[warn]"
	markFail = "[fail]"
)

// The doctor echoes serve's canonical enginesImagePointer (defined in serve.go)
// so the two commands can't drift on where the real engines live.

// portCheck is one endpoint the emulator can bind. required marks a port that
// serve would bind with the same flags: in use, it is a genuine blocker. The port
// of a provider that isn't started is only a warning.
type portCheck struct {
	label    string
	port     string
	required bool
}

// portChecks returns the ports a serve started with c would bind. An empty
// --k8s-port or --gcp-grpc-port turns that endpoint off, so it isn't checked.
func portChecks(c *serveflags.CommonConfig) ([]portCheck, error) {
	started, err := serveflags.ParseProviders(c.Providers)
	if err != nil {
		return nil, err
	}

	checks := []portCheck{
		{labelAWS, c.AWSPort, slices.Contains(started, provAWS)},
		{labelAzure, c.AzurePort, slices.Contains(started, provAzure)},
		{labelGCP, c.GCPPort, slices.Contains(started, provGCP)},
	}

	if c.GCPGRPCPort != "" {
		checks = append(checks, portCheck{labelGCPGRPC, c.GCPGRPCPort, true})
	}

	if c.K8sPort != "" {
		checks = append(checks, portCheck{labelKubernetes, c.K8sPort, true})
	}

	return append(checks, portCheck{labelOCI, c.OCIPort, slices.Contains(started, provOCI)}), nil
}

// checkPortFree reports whether a TCP listener can be bound at hostPort right
// now. This is a point-in-time probe: a "free" port can still be taken before
// `cloudemu serve` binds it (TOCTOU), which the report wording makes explicit.
func checkPortFree(hostPort string) bool {
	var lc net.ListenConfig

	ln, err := lc.Listen(context.Background(), "tcp", hostPort)
	if err != nil {
		return false
	}

	_ = ln.Close()

	return true
}

// dockerLine reports whether a `docker` binary is on PATH. Docker is needed only
// to run the :engines image, so its absence is a warning, never a failure.
// lookPath is injected (default exec.LookPath) so tests need no real docker.
func dockerLine(lookPath func(string) (string, error)) string {
	if path, err := lookPath("docker"); err == nil {
		return fmt.Sprintf("%s docker found at %s (only needed for the :engines image)", markPass, path)
	}

	return fmt.Sprintf("%s docker not found on PATH (only needed if you run the :engines image)", markWarn)
}

// writeDoctorReport writes the preflight report to w and returns the number of
// genuine blockers (required ports in use). portFree and lookPath are injected so
// the report is deterministic under test.
func writeDoctorReport(
	w io.Writer,
	host string,
	ports []portCheck,
	portFree func(string) bool,
	lookPath func(string) (string, error),
) int {
	fmt.Fprintln(w, "cloudemu doctor: preflight check")
	fmt.Fprintln(w)

	fmt.Fprintf(w, "%s version %s (commit %s, built %s by %s)\n", markPass, version, commit, date, builtBy)
	fmt.Fprintln(w)

	fmt.Fprintf(w, "Ports on %s (free = free at check time; a port can still be taken before serve binds it):\n", host)

	blockers := 0

	for _, p := range ports {
		hostPort := net.JoinHostPort(host, p.port)

		if portFree(hostPort) {
			fmt.Fprintf(w, "  %s %-14s %s  free (at check time)\n", markPass, p.label, hostPort)

			continue
		}

		if p.required {
			blockers++

			fmt.Fprintf(w, "  %s %-14s %s  in use: free it or pass a different --%s-port to serve\n",
				markFail, p.label, hostPort, portFlagHint(p.label))

			continue
		}

		fmt.Fprintf(w, "  %s %-14s %s  in use (not in --providers, so serve won't bind it)\n", markWarn, p.label, hostPort)
	}

	fmt.Fprintln(w)
	fmt.Fprintln(w, dockerLine(lookPath))
	fmt.Fprintln(w)

	fmt.Fprintln(w, "Real engines (postgres/redis/subprocess/docker/localfs) are NOT compiled into this lean")
	fmt.Fprintln(w, "binary. To run them, use the :engines image:")
	fmt.Fprintf(w, "  %s\n", enginesImagePointer)
	fmt.Fprintln(w)

	if blockers == 0 {
		fmt.Fprintf(w, "%s all preflight checks passed, ready to `cloudemu serve`.\n", markPass)
	} else {
		fmt.Fprintf(w, "%s %d required port(s) in use. Free them before `cloudemu serve`.\n", markFail, blockers)
	}

	return blockers
}

// portFlagHint maps a port label to the serve flag that overrides it, for the
// fix hint on an in-use required port.
func portFlagHint(label string) string {
	switch label {
	case labelAWS:
		return provAWS
	case labelAzure:
		return provAzure
	case labelGCP:
		return provGCP
	case labelKubernetes:
		return "k8s"
	case labelGCPGRPC:
		return "gcp-grpc"
	default:
		return provOCI
	}
}

// runDoctor runs the preflight check: build version, the ports of serve, docker
// availability, and where the real engines live. It prints a pass/warn/fail
// summary and returns a non-nil error only when a required port is in use.
func runDoctor(args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)

	// The flags of serve, so doctor checks what serve with the same flags would bind.
	var c serveflags.CommonConfig

	serveflags.RegisterCommon(fs, &c, os.Getenv)

	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "Usage: cloudemu doctor [serve flags]\n\n"+
			"Preflight check: build version, the ports serve would bind are free, docker availability.\n"+
			"Pass the flags you give serve, such as --providers and the ports.\n\nFlags:\n")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		return ignoreHelp(err)
	}

	if err := serveflags.RejectArgs(fs); err != nil {
		return err
	}

	ports, err := portChecks(&c)
	if err != nil {
		return err
	}

	blockers := writeDoctorReport(os.Stdout, c.Host, ports, checkPortFree, exec.LookPath)
	if blockers > 0 {
		return errPreflightBlocker
	}

	return nil
}
