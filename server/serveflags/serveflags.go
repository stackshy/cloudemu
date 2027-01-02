// Package serveflags is the shared, dependency-light source of truth for the
// standalone emulator's command-line flags.
//
// Both serve entrypoints (the lean cmd/cloudemu binary and the
// batteries-included contrib/server, the :engines image) register their common
// flags from here and build the same serverkit.Config, so the ~30 flags cannot
// drift between the two mains. The engine selectors are a single shared list
// (EngineFlags) both sides range over.
//
// The package imports only the standard library, the core config package,
// the list of AWS regions, and serverkit; it NEVER imports an engine constructor or a contrib package (guarded
// by a dep test), so the lean binary stays free of the heavy engine dependencies.
package serveflags

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/vcr"
	"github.com/stackshy/cloudemu/v2/internal/awsregions"
	"github.com/stackshy/cloudemu/v2/server/serverkit"
)

// defaultShutdownTimeout is the time a stop has for open requests and the start
// of the final save.
const defaultShutdownTimeout = 10 * time.Second

// defaultK8sProgressionInterval is the Pod-lifecycle ticker cadence when
// --k8s-progression is on and no interval is given.
const defaultK8sProgressionInterval = time.Second

// defaultTickInterval is how often serve calls the services' Tick when no
// interval is given.
const defaultTickInterval = time.Second

var (
	// ErrTLSPairRequired is returned when only one of --tls-cert/--tls-key is set.
	ErrTLSPairRequired = errors.New("--tls-cert and --tls-key must be given together")
	// ErrStateFileRequired is returned when --persist is set without --state-file.
	ErrStateFileRequired = errors.New("--persist requires --state-file")
	// ErrUnknownRegion is returned when --region names no AWS region while the
	// AWS provider runs.
	ErrUnknownRegion = errors.New("--region is not an AWS region")
	// ErrNoProviders is returned when --providers resolves to an empty set.
	ErrNoProviders = errors.New("no providers selected")
	// ErrUnknownProvider is returned for a --providers value outside aws/azure/gcp/oci.
	ErrUnknownProvider = errors.New("unknown provider (want aws, azure, gcp, or oci)")
	// ErrVCRCassetteRequired is returned when --vcr is set without --vcr-cassette.
	ErrVCRCassetteRequired = errors.New("--vcr requires --vcr-cassette")
	// ErrNegativeTickInterval is returned for a --tick-interval below zero.
	ErrNegativeTickInterval = errors.New("--tick-interval must be 0 or more")
	// ErrStorageDirRequired is returned for --storage localfs with --persist
	// and no --storage-dir: the state file would point at object bytes in a
	// temporary dir that is gone after a restart.
	ErrStorageDirRequired = errors.New("--storage localfs with --persist requires --storage-dir")
)

// StorageLocalFS is the --storage value that keeps object bytes on the local
// filesystem.
const StorageLocalFS = "localfs"

// CheckStorage checks the storage engine flags against --persist.
func CheckStorage(storage, storageDir string, persist bool) error {
	if persist && storage == StorageLocalFS && storageDir == "" {
		return ErrStorageDirRequired
	}

	return nil
}

// StringList is a repeatable string flag (e.g. --tls-host a --tls-host b).
type StringList []string

func (s *StringList) String() string { return strings.Join(*s, ",") }

func (s *StringList) Set(v string) error {
	*s = append(*s, v)

	return nil
}

// DefaultAzureSubscription is the subscription that exists when no
// --azure-subscription is given.
const DefaultAzureSubscription = "00000000-0000-0000-0000-000000000000"

var errEmptySubscription = errors.New("the subscription id is empty")

// subscriptionFlag is a repeatable --azure-subscription. The values given
// replace the default.
type subscriptionFlag struct {
	ids   *[]string
	given bool
}

func (f *subscriptionFlag) String() string {
	if f.ids == nil {
		return ""
	}

	return strings.Join(*f.ids, ",")
}

func (f *subscriptionFlag) Set(v string) error {
	if v == "" {
		return errEmptySubscription
	}

	if !f.given {
		*f.ids, f.given = nil, true
	}

	*f.ids = append(*f.ids, v)

	return nil
}

// CommonConfig is the full set of serve flags shared by both entrypoints. Only
// the engine selectors (EngineFlags) live outside it; those are registered by
// contrib/server and stubbed by the lean binary.
type CommonConfig struct {
	Providers     string
	Host          string
	AdvertiseHost string
	AWSPort       string
	AzurePort     string
	GCPPort       string
	GCPGRPCPort   string
	OCIPort       string
	K8sPort       string

	AccountID          string
	AzureSubscriptions []string
	OCITenancy         string
	Region             string
	ProjectID          string
	GCPProjects        StringList

	OCIKMSEndpointDomain string

	Latency  time.Duration
	TLSCert  string
	TLSKey   string
	TLSHosts StringList

	AzureCertFile string

	EndpointsFile  string
	Admin          bool
	AdminToken     string
	AdminTokenFile string
	LogRequests    bool
	Quiet          bool
	EnforceAuth    bool
	AsyncSettle    bool

	ShutdownTimeout time.Duration

	Persist             bool
	StateFile           string
	PersistMetadataOnly bool
	PersistStrategy     string
	PersistInterval     time.Duration

	InitDir string

	K8sProgression         bool
	K8sProgressionInterval time.Duration
	K8sNodes               int

	TickInterval time.Duration

	VCRMode     string
	VCRCassette string
	VCRStrict   bool
}

// RegisterCommon registers every common serve flag against c. getenv is injected
// (cmd passes os.Getenv; tests pass a stub) so the environment fallbacks stay
// testable. The engine selectors are registered separately by each entrypoint.
func RegisterCommon(fs *flag.FlagSet, c *CommonConfig, getenv func(string) string) {
	// OCI is not started by default: it stays opt-in until its services land, so
	// the default set never binds a port that serves nothing.
	fs.StringVar(&c.Providers, "providers", "aws,azure,gcp", "comma-separated providers to start: aws,azure,gcp,oci")
	fs.StringVar(&c.Host, "host", "127.0.0.1", "host/interface to bind (use 0.0.0.0 to expose on the network)")
	fs.StringVar(&c.AdvertiseHost, "advertise-host", "",
		"host/IP the Kubernetes data-plane endpoint is advertised at in kubeconfigs and its TLS cert "+
			"(default: --host, or 127.0.0.1 when binding all interfaces such as 0.0.0.0 under Docker)")
	fs.StringVar(&c.AWSPort, "aws-port", "4566", "port for the AWS endpoint (HTTP)")
	fs.StringVar(&c.AzurePort, "azure-port", "4568", "port for the Azure endpoint (HTTPS)")
	fs.StringVar(&c.GCPPort, "gcp-port", "4569", "port for the GCP endpoint (HTTP)")
	fs.StringVar(&c.GCPGRPCPort, "gcp-grpc-port", "",
		"port for the GCP gRPC transport (health+reflection; empty disables it). Point *_EMULATOR_HOST clients here")
	fs.StringVar(&c.OCIPort, "oci-port", "4571", "port for the OCI endpoint (HTTP)")
	fs.StringVar(&c.OCIKMSEndpointDomain, "oci-kms-endpoint-domain", getenv("CLOUDEMU_OCI_KMS_ENDPOINT_DOMAIN"),
		"OCI Vault: report each vault's KMS endpoints as <label>-management.<domain> and <label>-crypto.<domain> "+
			"(e.g. kms.localhost; the hosts must resolve to the emulator) instead of the plain OCI address "+
			"(env CLOUDEMU_OCI_KMS_ENDPOINT_DOMAIN)")
	fs.StringVar(&c.K8sPort, "k8s-port", "4570", "port for the shared Kubernetes data-plane (HTTPS); empty to disable")
	fs.StringVar(&c.AccountID, "account-id", "000000000000", "AWS account ID (also GCP/OCI) reported by the emulator")
	c.AzureSubscriptions = []string{DefaultAzureSubscription}
	fs.Var(&subscriptionFlag{ids: &c.AzureSubscriptions}, "azure-subscription",
		"Azure subscription id that exists (a GUID; real Azure SDKs/CLIs require one), repeatable; "+
			"the first is the emulator's own. Requests in any other answer 404 SubscriptionNotFound")
	fs.StringVar(&c.OCITenancy, "oci-tenancy", config.DefaultTenancyOCID,
		"OCI tenancy OCID reported by the emulator; it is also the root compartment and "+
			"the Object Storage namespace is derived from it")
	fs.StringVar(&c.Region, "region", "us-east-1", "default region reported by the emulator")
	fs.StringVar(&c.ProjectID, "project-id", "cloudemu-local", "GCP project ID reported by the emulator")
	fs.Var(&c.GCPProjects, "gcp-project",
		"GCP project id that exists next to --project-id, repeatable. Requests in any other project are refused "+
			"until Cloud Resource Manager creates it")
	fs.DurationVar(&c.Latency, "latency", 0, "artificial latency added to every emulated call (e.g. 20ms)")
	fs.StringVar(&c.TLSCert, "tls-cert", "", "PEM cert file for the Azure HTTPS endpoint (default: a self-signed cert generated in memory)")
	fs.StringVar(&c.TLSKey, "tls-key", "", "PEM key file matching --tls-cert")
	fs.Var(&c.TLSHosts, "tls-host", "extra SAN host/IP for the generated self-signed cert (repeatable)")
	fs.StringVar(&c.AzureCertFile, "azure-cert-file", "",
		"write the certificate the Azure HTTPS endpoint serves (PEM) to this path, so local tools can trust it; "+
			"cloudemu start sets it so the snapshot, net and cost commands can use the Azure endpoint")
	fs.StringVar(&c.EndpointsFile, "endpoints-file", "", "write the resolved endpoints as JSON to this path")
	fs.BoolVar(&c.Admin, "admin", true,
		"mount the /_cloudemu control plane (reset, seed, snapshot, health) for test isolation; "+
			"under --enforce-auth it needs --admin-token")
	fs.BoolVar(&c.LogRequests, "log-requests", false, "log every HTTP request (method, path, status, duration)")
	fs.BoolVar(&c.Quiet, "quiet", false, "suppress the startup banner")
	fs.DurationVar(&c.ShutdownTimeout, "shutdown-timeout", defaultShutdownTimeout,
		"time a stop has for open requests; with --persist up to 4s of it are kept for the final save")
	fs.StringVar(&c.InitDir, "init-dir", "", "apply every *.json seed fixture in this directory on startup")
	fs.BoolVar(&c.AsyncSettle, "async-settle", envBoolOr(getenv, "CLOUDEMU_ASYNC_SETTLE", false),
		"resources report a realistic transient state (pending/creating/initiating/...) for a short settle window "+
			"before their final state (default off = terminal state immediately; env CLOUDEMU_ASYNC_SETTLE)")

	registerPersistFlags(fs, c, getenv)
	registerK8sProgressionFlags(fs, c, getenv)
	registerTickFlag(fs, c, getenv)
	registerEnforceAuthFlag(fs, c)
	registerAdminTokenFlags(fs, c, getenv)
	registerVCRFlags(fs, c)
}

// secretFlag is a string flag whose value never shows up in -h output, so an
// admin token taken from the environment is not echoed as the "default".
type secretFlag struct{ p *string }

func (secretFlag) String() string { return "" }

func (s secretFlag) Set(v string) error {
	*s.p = v

	return nil
}

// registerAdminTokenFlags registers the credential that guards the /_cloudemu
// control plane under --enforce-auth.
func registerAdminTokenFlags(fs *flag.FlagSet, c *CommonConfig, getenv func(string) string) {
	c.AdminToken = getenv("CLOUDEMU_ADMIN_TOKEN")
	fs.Var(secretFlag{&c.AdminToken}, "admin-token",
		"with --enforce-auth, the bearer token every /_cloudemu endpoint except health requires "+
			"(Authorization: Bearer <token>). Default: a random token generated at startup and printed once, or written "+
			"to --admin-token-file. Ignored without --enforce-auth, where the control plane stays open (env CLOUDEMU_ADMIN_TOKEN). "+
			"Under --enforce-auth there is no unsigned way to create the first IAM access key, so seed it with this token: "+
			`POST /_cloudemu/seed {"iamUsers":[{"name":"admin","accessKeys":[{"accessKeyId":"AKIA...","secretAccessKey":"..."}]}]}`)
	fs.StringVar(&c.AdminTokenFile, "admin-token-file", getenv("CLOUDEMU_ADMIN_TOKEN_FILE"),
		"with --enforce-auth, write the admin token to this file (mode 0600) instead of printing it; "+
			"cloudemu start sets it so the snapshot, net and cost commands find the token (env CLOUDEMU_ADMIN_TOKEN_FILE)")
}

// registerVCRFlags registers the record/replay (VCR) flag group. --vcr selects
// the mode; the cassette path and strict-match knob only matter when it is set.
func registerVCRFlags(fs *flag.FlagSet, c *CommonConfig) {
	fs.StringVar(&c.VCRMode, "vcr", "", "record/replay the wire protocol: record|replay (default off); requires --vcr-cassette")
	fs.StringVar(&c.VCRCassette, "vcr-cassette", "", "path to the VCR cassette JSON (written in record mode, loaded in replay mode)")
	fs.BoolVar(&c.VCRStrict, "vcr-strict", true,
		"replay: fail an unmatched request with 501 instead of falling through to the real handler")
}

// registerPersistFlags registers the persistence flag group, whose knobs only
// matter with --persist.
func registerPersistFlags(fs *flag.FlagSet, c *CommonConfig, getenv func(string) string) {
	fs.BoolVar(&c.Persist, "persist", false, "save state to --state-file on shutdown and restore it on startup (includes object bodies)")
	fs.StringVar(&c.StateFile, "state-file", "", "path to the state file; the state is in <state-file>.d next to it (required with --persist)")
	fs.BoolVar(&c.PersistMetadataOnly, "persist-metadata-only", false, "persist resource structure but omit object bodies (smaller snapshot)")
	fs.StringVar(&c.PersistStrategy, "persist-strategy", envStrOr(getenv, "CLOUDEMU_PERSIST_STRATEGY", serverkit.DefaultPersistStrategy),
		"when to save with --persist: scheduled|on-request|on-shutdown|manual (env CLOUDEMU_PERSIST_STRATEGY)")
	fs.DurationVar(&c.PersistInterval, "persist-interval",
		envDurationOr(getenv, "CLOUDEMU_PERSIST_INTERVAL", serverkit.DefaultPersistInterval),
		"save cadence for --persist-strategy=scheduled (env CLOUDEMU_PERSIST_INTERVAL)")
}

// registerTickFlag registers the cadence of the services' background tick.
func registerTickFlag(fs *flag.FlagSet, c *CommonConfig, getenv func(string) string) {
	fs.DurationVar(&c.TickInterval, "tick-interval",
		envDurationOr(getenv, "CLOUDEMU_TICK_INTERVAL", defaultTickInterval),
		"how often time-driven work runs, such as CloudWatch alarm evaluation; 0 turns it off (env CLOUDEMU_TICK_INTERVAL)")
}

// registerK8sProgressionFlags registers the KWOK-style staged Pod lifecycle knobs.
func registerK8sProgressionFlags(fs *flag.FlagSet, c *CommonConfig, getenv func(string) string) {
	fs.BoolVar(&c.K8sProgression, "k8s-progression", envBoolOr(getenv, "CLOUDEMU_K8S_PROGRESSION", false),
		"Kubernetes: client-created Pods start Pending and visibly progress to Running on a ticker "+
			"(default off = instant Running; env CLOUDEMU_K8S_PROGRESSION)")
	fs.DurationVar(&c.K8sProgressionInterval, "k8s-progression-interval",
		envDurationOr(getenv, "CLOUDEMU_K8S_PROGRESSION_INTERVAL", defaultK8sProgressionInterval),
		"cadence of the --k8s-progression Pod-lifecycle ticker (env CLOUDEMU_K8S_PROGRESSION_INTERVAL)")
	fs.IntVar(&c.K8sNodes, "k8s-nodes", envIntOr(getenv, "CLOUDEMU_K8S_NODES", 1),
		"Kubernetes: number of synthetic nodes each cluster seeds, fixed at creation (default 1 = single node; "+
			">1 seeds a tainted control-plane node plus workers and turns on the first-fit scheduler with "+
			"nodeSelector/taints/resource-request placement; env CLOUDEMU_K8S_NODES)")
}

// registerEnforceAuthFlag registers --enforce-auth with the full SigV4/Bearer
// usage. This is the single shared usage string for both entrypoints.
func registerEnforceAuthFlag(fs *flag.FlagSet, c *CommonConfig) {
	fs.BoolVar(&c.EnforceAuth, "enforce-auth", false,
		"require authentication on each request; off by default. AWS: verify the SigV4 signature against a registered IAM access "+
			"key or an STS temporary (ASIA) credential (403 on failure). ASIA credentials are verified against the secret STS "+
			"recorded when it issued them, and unknown or expired sessions are rejected. Each request is then authorized against "+
			"the caller's IAM policies: per operation for query and JSON-RPC services, S3 (on bucket and object ARNs) and Lambda "+
			"(on function, version, alias, layer and event source mapping ARNs, with the function's resource-based policy for "+
			"Invoke and function URLs; a function URL with AuthType NONE is public only when that policy grants public access), "+
			"Route 53 (on hosted zone, health check and change ARNs), CloudFront (on distribution ARNs) and EKS (on cluster, "+
			"nodegroup, Fargate profile, add-on and access entry ARNs), "+
			"and at service level for the other REST services (only a service-wide grant such as elasticfilesystem:* passes, so fine-grained "+
			"policies on them are denied until per-operation checks land). Root and users with no policies are unrestricted. "+
			"AssumeRole is decided by the role's trust policy for the signed caller, and signed AssumeRoleWithWebIdentity/SAML "+
			"calls are refused. Azure: "+
			"validate each request's Bearer token claims (accepted audience, expiry, a principal claim) and reject "+
			"missing/malformed/expired/wrong-audience tokens with 401. The token signature is not verified (no Azure AD signing "+
			"key), so this is claims-based authentication only; RBAC authorization is a follow-up. "+
			"GCP: require a bearer token from the emulator's /token endpoint (service-account key, jwt-bearer grant), from "+
			"generateAccessToken, a self-signed service-account JWT, or the --admin-token (401 otherwise); no role checks yet. "+
			"OCI: require a request signature made with an API key a user holds (UploadApiKey), or the --admin-token as a "+
			"bearer token (401 NotAuthenticated otherwise). Kubernetes: require the bearer token of the cluster's kubeconfig, "+
			"an aws eks get-token token (EKS), an emulator GCP access token (GKE) or the --admin-token; anonymous requests get "+
			"401 on EKS and 403 elsewhere, and the health endpoints stay open. "+
			"The /_cloudemu admin endpoints "+
			"(all but health) then require the --admin-token bearer token")
}

// Validate checks the cross-field constraints both entrypoints share: --tls-cert
// and --tls-key must be given together, and --persist requires --state-file.
func (c *CommonConfig) Validate() error {
	if (c.TLSCert == "") != (c.TLSKey == "") {
		return ErrTLSPairRequired
	}

	if c.Persist && c.StateFile == "" {
		return ErrStateFileRequired
	}

	if c.TickInterval < 0 {
		return ErrNegativeTickInterval
	}

	if err := c.checkRegion(); err != nil {
		return err
	}

	if c.VCRMode != "" {
		if _, err := vcr.ParseMode(c.VCRMode); err != nil {
			return err
		}

		if c.VCRCassette == "" {
			return ErrVCRCassetteRequired
		}
	}

	return nil
}

// ToServerkitConfig maps the resolved common flags onto a serverkit.Config for
// the given (already parsed) provider selection. The three identity options
// (account/region/project) go into BaseOptions here; contrib sets its engines
// in Config.Engines afterwards.
func (c *CommonConfig) ToServerkitConfig(providers []string) serverkit.Config {
	return serverkit.Config{
		Providers: providers,
		Host:      c.Host,
		Ports: map[string]string{
			"aws":   c.AWSPort,
			"azure": c.AzurePort,
			"gcp":   c.GCPPort,
			"oci":   c.OCIPort,
		},
		K8sPort:                c.K8sPort,
		GCPGRPCPort:            c.GCPGRPCPort,
		AdvertiseHost:          c.AdvertiseHost,
		K8sProgression:         c.K8sProgression,
		K8sProgressionInterval: c.K8sProgressionInterval,
		K8sNodes:               c.K8sNodes,
		TickInterval:           c.TickInterval,
		AzureSubscriptions:     c.AzureSubscriptions,
		OCIKMSEndpointDomain:   c.OCIKMSEndpointDomain,
		Admin:                  c.Admin,
		AdminToken:             c.AdminToken,
		AdminTokenFile:         c.AdminTokenFile,
		Persist:                c.Persist,
		StateFile:              c.StateFile,
		PersistMetadataOnly:    c.PersistMetadataOnly,
		PersistStrategy:        c.PersistStrategy,
		PersistInterval:        c.PersistInterval,
		InitDir:                c.InitDir,
		TLSCert:                c.TLSCert,
		TLSKey:                 c.TLSKey,
		TLSHosts:               c.TLSHosts,
		AzureCertFile:          c.AzureCertFile,
		Latency:                c.Latency,
		LogRequests:            c.LogRequests,
		Quiet:                  c.Quiet,
		EnforceAuth:            c.EnforceAuth,
		AsyncSettle:            c.AsyncSettle,
		EndpointsFile:          c.EndpointsFile,
		ShutdownTimeout:        c.ShutdownTimeout,
		VCRMode:                c.VCRMode,
		VCRCassette:            c.VCRCassette,
		VCRStrict:              c.VCRStrict,
		BaseOptions: []config.Option{
			config.WithAccountID(c.AccountID),
			config.WithRegion(c.Region),
			config.WithProjectID(c.ProjectID),
			config.WithGCPProjects(c.GCPProjects...),
			config.WithTenancyOCID(c.OCITenancy),
		},
		Out: os.Stdout,
	}
}

// checkRegion checks --region when the AWS provider runs. The other clouds have
// region names of their own.
func (c *CommonConfig) checkRegion() error {
	sel, err := ParseProviders(c.Providers)
	if err != nil || !slices.Contains(sel, "aws") || awsregions.Known(c.Region) {
		return nil //nolint:nilerr // the entrypoints report a bad --providers themselves.
	}

	return fmt.Errorf("%w: %q", ErrUnknownRegion, c.Region)
}

var errUnexpectedArg = errors.New("unexpected argument")

// RejectArgs returns an error when a word that is not a flag is left after
// parsing. The flag package stops at the first such word, so every flag after it
// would otherwise be ignored without a message.
func RejectArgs(fs *flag.FlagSet) error {
	if fs.NArg() == 0 {
		return nil
	}

	return fmt.Errorf("%w %q: flags after it are not read (write a boolean flag as --flag or --flag=false)", errUnexpectedArg, fs.Arg(0))
}

// ParseProviders converts the --providers flag into a de-duplicated, validated
// provider list. Both entrypoints use it so they accept the same values.
func ParseProviders(s string) ([]string, error) {
	seen := map[string]bool{}

	var out []string

	for _, raw := range strings.Split(s, ",") {
		p := strings.TrimSpace(strings.ToLower(raw))
		if p == "" {
			continue
		}

		if p != "aws" && p != "azure" && p != "gcp" && p != "oci" {
			return nil, fmt.Errorf("%w: %q", ErrUnknownProvider, p)
		}

		if !seen[p] {
			seen[p] = true

			out = append(out, p)
		}
	}

	if len(out) == 0 {
		return nil, ErrNoProviders
	}

	return out, nil
}

// envStrOr returns the environment value for key, or def when it is unset/empty.
func envStrOr(getenv func(string) string, key, def string) string {
	if v := getenv(key); v != "" {
		return v
	}

	return def
}

// envDurationOr parses the environment value for key as a duration, or returns
// def when it is unset/empty/unparseable.
func envDurationOr(getenv func(string) string, key string, def time.Duration) time.Duration {
	v := getenv(key)
	if v == "" {
		return def
	}

	d, err := time.ParseDuration(v)
	if err != nil {
		return def
	}

	return d
}

// envIntOr reads the environment value for key as a base-10 integer, or returns
// def when it is unset/empty/unparseable.
func envIntOr(getenv func(string) string, key string, def int) int {
	v := strings.TrimSpace(getenv(key))
	if v == "" {
		return def
	}

	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}

	return n
}

// envBoolOr reads the environment value for key as a boolean (1/true/yes/on,
// case-insensitive), or returns def when it is unset/empty/unrecognized.
func envBoolOr(getenv func(string) string, key string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(getenv(key))) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}
