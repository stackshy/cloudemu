package cloudfunctions

import (
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Runtime generations and release stages, as ListRuntimes reports them.
const (
	EnvironmentGen1 = "GEN_1"
	EnvironmentGen2 = "GEN_2"

	stageGA             = "GA"
	stageDeprecated     = "DEPRECATED"
	stageDecommissioned = "DECOMMISSIONED"

	// The dates shared by the runtimes retired together in 2024.
	legacyDeprecation  = "2024-01-30"
	legacyDecommission = "2025-01-30"
)

// Runtime is one language runtime available to one generation of functions.
// The dates are zero when Google has not published them.
type Runtime struct {
	Name             string
	DisplayName      string
	Environment      string
	Stage            string
	DeprecationDate  time.Time
	DecommissionDate time.Time
}

type runtimeEntry struct {
	name, display string
	gen1          bool
	deprecation   string
	decommission  string
}

// runtimeTable is the support schedule published at
// https://cloud.google.com/functions/docs/runtime-support. Runtimes without
// gen1 set are offered to 2nd gen functions only.
func runtimeTable() []runtimeEntry {
	return []runtimeEntry{
		{"nodejs26", "Node.js 26", false, "2029-04-30", "2029-10-31"},
		{"nodejs24", "Node.js 24", false, "2028-04-30", "2028-10-31"},
		{"nodejs22", "Node.js 22", true, "2027-04-30", "2027-10-31"},
		{"nodejs20", "Node.js 20", true, "2026-04-30", "2026-10-30"},
		{"nodejs18", "Node.js 18", true, "2025-04-30", "2025-10-30"},
		{"nodejs16", "Node.js 16", true, legacyDeprecation, legacyDecommission},
		{"nodejs14", "Node.js 14", true, legacyDeprecation, legacyDecommission},
		{"nodejs12", "Node.js 12", true, legacyDeprecation, legacyDecommission},
		{"nodejs10", "Node.js 10", true, legacyDeprecation, legacyDecommission},
		{"python315", "Python 3.15", false, "2031-10-10", "2032-04-10"},
		{"python314", "Python 3.14", false, "2030-10-10", "2031-04-10"},
		{"python313", "Python 3.13", false, "2029-10-10", "2030-04-10"},
		{"python312", "Python 3.12", true, "2028-10-02", "2029-04-02"},
		{"python311", "Python 3.11", true, "2027-10-24", "2028-04-24"},
		{"python310", "Python 3.10", true, "2026-10-04", "2027-04-04"},
		{"python39", "Python 3.9", true, "2025-10-05", "2026-04-05"},
		{"python38", "Python 3.8", true, "2024-10-14", "2025-10-14"},
		{"python37", "Python 3.7", true, legacyDeprecation, legacyDecommission},
		{"go127", "Go 1.27", false, "", ""},
		{"go126", "Go 1.26", false, "", ""},
		{"go125", "Go 1.25", false, "2026-10-01", "2027-04-01"},
		{"go124", "Go 1.24", false, "2026-09-02", "2027-03-02"},
		{"go123", "Go 1.23", false, "2026-02-21", "2026-08-21"},
		{"go122", "Go 1.22", false, "2026-01-28", "2026-07-28"},
		{"go121", "Go 1.21", true, "2025-09-03", "2026-03-03"},
		{"go120", "Go 1.20", true, "2024-05-01", "2025-05-01"},
		{"go119", "Go 1.19", true, "2024-04-30", legacyDecommission},
		{"go118", "Go 1.18", true, legacyDeprecation, legacyDecommission},
		{"go116", "Go 1.16", true, legacyDeprecation, legacyDecommission},
		{"go113", "Go 1.13", true, legacyDeprecation, legacyDecommission},
		{"java25", "Java 25", false, "", ""},
		{"java21", "Java 21", false, "", ""},
		{"java17", "Java 17", true, "", ""},
		{"java11", "Java 11", true, "2024-10-31", "2025-10-31"},
		{"ruby40", "Ruby 4.0", false, "2029-03-31", "2029-09-30"},
		{"ruby34", "Ruby 3.4", false, "2028-03-31", "2028-09-30"},
		{"ruby33", "Ruby 3.3", true, "2027-03-31", "2027-09-30"},
		{"ruby32", "Ruby 3.2", true, "2026-03-31", "2026-09-30"},
		{"ruby30", "Ruby 3.0", true, "2024-03-31", "2025-03-31"},
		{"ruby27", "Ruby 2.7", true, legacyDeprecation, legacyDecommission},
		{"ruby26", "Ruby 2.6", true, legacyDeprecation, legacyDecommission},
		{"php85", "PHP 8.5", false, "2029-12-31", "2030-06-30"},
		{"php84", "PHP 8.4", false, "2028-12-31", "2029-06-30"},
		{"php83", "PHP 8.3", false, "2027-12-31", "2028-06-30"},
		{"php82", "PHP 8.2", true, "2026-12-31", "2027-06-30"},
		{"php81", "PHP 8.1", true, "2025-12-31", "2026-06-30"},
		{"php74", "PHP 7.4", true, legacyDeprecation, legacyDecommission},
		{"dotnet10", ".NET 10", false, "2028-11-14", "2029-05-14"},
		{"dotnet8", ".NET 8", false, "2026-11-10", "2027-05-10"},
		{"dotnet6", ".NET 6", true, "2024-11-12", "2025-11-12"},
		{"dotnet3", ".NET Core 3", true, legacyDeprecation, legacyDecommission},
	}
}

// Runtimes lists the runtimes of every generation, with each release stage
// judged against the mock's clock.
func (m *Mock) Runtimes() []Runtime {
	now := m.opts.Clock.Now()

	var out []Runtime

	for _, e := range runtimeTable() {
		rt := Runtime{
			Name:             e.name,
			DisplayName:      e.display,
			DeprecationDate:  parseDate(e.deprecation),
			DecommissionDate: parseDate(e.decommission),
		}
		rt.Stage = stageAt(now, rt.DeprecationDate, rt.DecommissionDate)

		if e.gen1 {
			rt.Environment = EnvironmentGen1
			out = append(out, rt)
		}

		rt.Environment = EnvironmentGen2
		out = append(out, rt)
	}

	return out
}

func parseDate(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return time.Time{}
	}

	return t
}

func stageAt(now, deprecation, decommission time.Time) string {
	switch {
	case !decommission.IsZero() && !now.Before(decommission):
		return stageDecommissioned
	case !deprecation.IsZero() && !now.Before(deprecation):
		return stageDeprecated
	}

	return stageGA
}

// ValidateRuntimeForEnv rejects an empty, unknown, wrong-generation, or
// decommissioned runtime, judged against the mock's clock.
func (m *Mock) ValidateRuntimeForEnv(field, runtime, env string) error {
	return m.validateRuntime(field, runtime, env)
}

func (m *Mock) validateRuntimeAnyEnv(field, runtime string) error {
	return m.validateRuntime(field, runtime, "")
}

func (m *Mock) validateRuntime(field, runtime, env string) error {
	if runtime == "" {
		return ValidateRuntime(field, runtime)
	}

	for _, e := range runtimeTable() {
		if e.name != runtime {
			continue
		}

		if env == EnvironmentGen1 && !e.gen1 {
			return cerrors.Newf(cerrors.InvalidArgument,
				"%s: runtime %q is not supported in %s; use %s or a 1st gen runtime.",
				field, runtime, EnvironmentGen1, EnvironmentGen2)
		}

		stage := stageAt(m.opts.Clock.Now(), parseDate(e.deprecation), parseDate(e.decommission))
		if stage == stageDecommissioned {
			return cerrors.Newf(cerrors.InvalidArgument,
				"%s: runtime %q was decommissioned on %s and cannot be used for new or updated functions.",
				field, runtime, e.decommission)
		}

		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument, "%s: unsupported runtime %q.", field, runtime)
}
