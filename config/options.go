package config

import (
	"encoding/base64"
	"sync/atomic"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// Defaults applied when a caller sets no corresponding option.
const (
	// DefaultRegion is an AWS region name, so providers with unrelated region
	// naming compare against it to tell "unset" from "chosen".
	DefaultRegion = "us-east-1"

	// DefaultOCIRegion is used when Region is still DefaultRegion.
	DefaultOCIRegion = "us-ashburn-1"

	// DefaultRealm is the OCI realm new OCIDs are minted in. Aliased from
	// idgen, which owns the OCID format, so the two cannot drift.
	DefaultRealm = idgen.DefaultRealm

	// DefaultTenancyOCID is the built-in tenancy, and the root compartment.
	DefaultTenancyOCID = "ocid1.tenancy.oc1..aaaaaaaacloudemulocaltenancy"
)

// ClusterCA is the certificate authority the Kubernetes data plane is served
// with and every managed cluster advertises.
type ClusterCA interface {
	// CertPEM returns the CA certificate in PEM.
	CertPEM() []byte
}

// Options holds configuration for cloudemu services.
type Options struct {
	Clock     Clock
	Region    string
	Latency   time.Duration
	AccountID string
	ProjectID string
	// AzureSubscriptions are Azure subscriptions that exist next to AccountID,
	// the provider's own.
	AzureSubscriptions []string
	// GCPProjects are GCP projects that exist next to ProjectID, the provider's
	// own.
	GCPProjects []string
	// OCI identity. TenancyOCID is the root compartment; CompartmentID is
	// where resources land when a caller names none, and defaults to it.
	TenancyOCID   string
	CompartmentID string
	Realm         string

	// DatabaseEngine optionally backs relational-database instances with a real
	// engine (opt-in). Nil (the default) keeps instances in-memory with
	// synthetic endpoints.
	DatabaseEngine DatabaseEngine

	// CacheEngine optionally backs cache instances with a real cache server
	// (opt-in). Nil (the default) keeps caches in-memory with synthetic
	// endpoints.
	CacheEngine CacheEngine

	// FunctionEngine optionally executes real function code on Invoke (opt-in).
	// Nil (the default) returns a stub payload without running any code.
	FunctionEngine FunctionEngine

	// ComputeEngine optionally backs virtual-machine instances with a real
	// backing (opt-in). Nil (the default) keeps instances in-memory with
	// synthetic state.
	ComputeEngine ComputeEngine

	// ContainerEngine optionally backs container workloads with real containers
	// (opt-in). Nil (the default) keeps workloads in-memory with synthetic state.
	ContainerEngine ContainerEngine

	// StorageEngine optionally persists object-storage bytes to a real backing
	// (opt-in). Nil (the default) keeps object bytes in-memory.
	StorageEngine StorageEngine

	// AsyncSettle, when true, makes resources report a realistic intermediate
	// state (pending/creating/PENDING_VALIDATION/RUNNING) for a short settle
	// window after creation before their final state. Default false, which keeps
	// every resource reporting its terminal state immediately (the historical
	// behavior). See internal/settle.
	AsyncSettle bool

	// EnforceAuth, when true, turns on request authentication for every provider
	// wire server. AWS verifies the SigV4 signature on each request against a
	// registered IAM access key (rejecting bad/missing signatures with 403) and
	// gates JSON-RPC operations through IAM authorization. Azure validates each
	// request's Bearer token claims (audience, expiry, principal) and rejects
	// missing/malformed/expired/wrong-audience tokens with 401. The token
	// signature is NOT verified, because cloudemu has no Azure AD signing key, so
	// Azure enforcement is claims-based authentication only. GCP requires a
	// bearer token the emulator issued (or the admin token), authentication only.
	// OCI requires a request signature from a known API key, and the Kubernetes
	// data plane the token issued for the cluster. See WithEnforceAuth for the exact scope and limitations. Default false,
	// which accepts any credentials as before (the historical behavior).
	EnforceAuth bool

	// StateGate is the serve process's writer gate. Background work that
	// changes state outside a request enters it, so a snapshot sees one
	// instant. Nil (the default, and the library) makes entering a no-op.
	StateGate *snapshot.Gate

	// ClusterCA is the CA the clusters of EKS, AKS, ARO, ROSA and GKE
	// advertise. Without WithClusterCA the first of these services makes one
	// for its provider.
	ClusterCA ClusterCA

	// Interceptors wrap every driver call (see WithInterceptors). Nil runs
	// each call straight on the provider.
	Interceptors []Interceptor

	// teardownFailures counts the calls of EngineTeardownFailed.
	teardownFailures atomic.Int64
}

// SettleDuration returns d when asynchronous state settling is enabled and 0
// when it is not, so a provider can write `settle.Pending(state, now,
// o.SettleDuration(settle.DefaultInstanceSettle))` at one call site and have the
// window be inactive (immediate final state) unless the caller opted in.
func (o *Options) SettleDuration(d time.Duration) time.Duration {
	if o.AsyncSettle {
		return d
	}

	return 0
}

// ClusterCAData returns the cluster CA the way the cloud APIs and kubeconfigs
// carry it: base64 of the PEM certificate. It is empty without a ClusterCA.
func (o *Options) ClusterCAData() string {
	if o == nil || o.ClusterCA == nil {
		return ""
	}

	return base64.StdEncoding.EncodeToString(o.ClusterCA.CertPEM())
}

// OCIRegion returns the region OCI services should use, substituting an OCI
// region when the caller left Region at the AWS default.
func (o *Options) OCIRegion() string {
	if o.Region == "" || o.Region == DefaultRegion {
		return DefaultOCIRegion
	}

	return o.Region
}

// Option is a functional option for configuring cloudemu services.
type Option func(*Options)

// NewOptions creates Options from the given functional options.
func NewOptions(opts ...Option) *Options {
	o := &Options{
		Clock:       RealClock{},
		Region:      DefaultRegion,
		AccountID:   "123456789012",
		ProjectID:   "mock-project",
		TenancyOCID: DefaultTenancyOCID,
		Realm:       DefaultRealm,
	}
	for _, opt := range opts {
		opt(o)
	}

	// Applied after the options so a custom tenancy becomes the default
	// compartment rather than the built-in root.
	if o.CompartmentID == "" {
		o.CompartmentID = o.TenancyOCID
	}

	return o
}

// WithDatabaseEngine sets the real database engine backing relational-database
// instances. Nil (the default) keeps the emulator in-memory.
func WithDatabaseEngine(e DatabaseEngine) Option {
	return func(o *Options) {
		o.DatabaseEngine = e
	}
}

// WithCacheEngine sets the real cache engine backing cache instances. Nil (the
// default) keeps the emulator in-memory.
func WithCacheEngine(e CacheEngine) Option {
	return func(o *Options) {
		o.CacheEngine = e
	}
}

// WithFunctionEngine sets the real function engine that executes function code
// on Invoke. Nil (the default) returns a stub payload without running code.
func WithFunctionEngine(e FunctionEngine) Option {
	return func(o *Options) {
		o.FunctionEngine = e
	}
}

// WithComputeEngine sets the real compute engine backing virtual-machine
// instances. Nil (the default) keeps the emulator in-memory.
func WithComputeEngine(e ComputeEngine) Option {
	return func(o *Options) {
		o.ComputeEngine = e
	}
}

// WithContainerEngine sets the real container engine backing container
// workloads. Nil (the default) keeps the emulator in-memory.
func WithContainerEngine(e ContainerEngine) Option {
	return func(o *Options) {
		o.ContainerEngine = e
	}
}

// WithStorageEngine sets the real storage engine that persists object-storage
// bytes (opt-in). Nil (the default) keeps object bytes in-memory.
func WithStorageEngine(e StorageEngine) Option {
	return func(o *Options) {
		o.StorageEngine = e
	}
}

// WithClock sets the clock implementation.
func WithClock(c Clock) Option {
	return func(o *Options) {
		o.Clock = c
	}
}

// WithStateGate sets the writer gate background work enters. Serve sets the
// App's Gate; the library leaves it nil.
func WithStateGate(g *snapshot.Gate) Option {
	return func(o *Options) {
		o.StateGate = g
	}
}

// WithClusterCA sets the CA managed Kubernetes clusters advertise. Without it
// each provider makes a CA of its own.
func WithClusterCA(ca ClusterCA) Option {
	return func(o *Options) {
		o.ClusterCA = ca
	}
}

// WithAsyncSettle enables realistic post-creation state settling (resources
// report an intermediate state for a short window before their final state).
// Off by default. Pair with a FakeClock to drive the transition deterministically
// in tests. See internal/settle.
func WithAsyncSettle() Option {
	return func(o *Options) {
		o.AsyncSettle = true
	}
}

// WithEnforceAuth turns on request authentication for every provider wire
// server. Off by default, which accepts any credentials (the historical
// behavior).
//
// AWS: SigV4 authentication and IAM authorization. The wire server verifies
// each request's signature against a registered IAM access key (rejecting
// bad/missing signatures with 403) and then checks the caller's IAM policies
// before dispatch.
//   - Authentication scope: long-term (AKIA) access-key signatures are verified;
//     STS temporary (ASIA) credentials are accepted without signature
//     verification (a follow-up), and request timestamps are not checked for
//     expiry.
//   - Authorization scope: enforced for JSON-RPC services (DynamoDB, KMS, SQS,
//     …), where the operation is bound to the X-Amz-Target header the dispatcher
//     routes on. Query and REST services are authenticated only: their executed
//     operation's IAM service cannot be soundly determined before dispatch, so
//     action+resource authorization for them is a follow-up. Authorization is
//     action-level (resource "*").
//   - Foundation limitation: authorization applies only to principals that have
//     IAM policies defined. A valid IAM user or role with NO policies is left
//     unrestricted here (real AWS implicit-denies a policy-less principal), and
//     the account-admin/root and ASIA bootstrap identities are always allowed.
//
// GCP: bearer authentication. Each request needs an "Authorization: Bearer"
// token that is an access token the emulator issued (from its /token endpoint,
// which takes the jwt-bearer grant with a service-account key created by
// keys.create, or from generateAccessToken), a JWT self-signed with such a key,
// or the serve admin token. Anything else gets Google's 401 UNAUTHENTICATED.
// The token endpoint, API discovery, GCS signed URLs and /_cloudemu need no
// token.
//   - This is authentication only: project IAM roles are not evaluated, and API
//     keys (?key=) are refused.
//
// Azure: claims-based bearer authentication. The wire server requires an
// "Authorization: Bearer <jwt>" on each request, validates the token's claims
// (a well-formed three-part JWT, an accepted Azure audience, an un-expired
// "exp", and a principal claim: oid, appid/azp or sub), resolves the principal
// onto the request context, and rejects missing/malformed/expired/wrong-audience
// tokens with 401 InvalidAuthenticationToken.
//   - Documented limitation: the token SIGNATURE is NOT verified. Azure tokens
//     are signed by Azure AD's private key, which the emulator does not hold, so
//     (unlike AWS SigV4) it cannot cryptographically verify a real Azure token.
//     Azure enforcement therefore validates token structure and claims only;
//     signature verification / emulator-issued tokens are a possible later
//     enhancement.
//   - This is authentication only. Azure RBAC (role-assignment) authorization is
//     a follow-up.
//
// OCI: signature authentication. Each request needs an OCI request signature
// made with an API key a user holds, or the serve admin token as a bearer
// token; anything else gets 401 NotAuthenticated. IAM policies are not
// evaluated.
//
// Kubernetes: each cluster takes the bearer token its kubeconfig carries, plus
// the tokens its cloud issues (aws eks get-token for EKS, emulator access
// tokens for GKE). There is no RBAC.
func WithEnforceAuth() Option {
	return func(o *Options) {
		o.EnforceAuth = true
	}
}

// WithRegion sets the cloud region.
func WithRegion(region string) Option {
	return func(o *Options) {
		o.Region = region
	}
}

// WithLatency sets simulated latency for operations.
func WithLatency(d time.Duration) Option {
	return func(o *Options) {
		o.Latency = d
	}
}

// WithAccountID sets the cloud account ID.
func WithAccountID(id string) Option {
	return func(o *Options) {
		o.AccountID = id
	}
}

// WithAzureSubscriptions adds Azure subscriptions that exist from the start,
// next to the one of WithAccountID. A request in any other is refused with
// SubscriptionNotFound.
func WithAzureSubscriptions(ids ...string) Option {
	return func(o *Options) {
		o.AzureSubscriptions = append(o.AzureSubscriptions, ids...)
	}
}

// WithProjectID sets the cloud project ID.
func WithProjectID(id string) Option {
	return func(o *Options) {
		o.ProjectID = id
	}
}

// WithGCPProjects adds GCP projects that exist from the start, next to the one of
// WithProjectID. A call in any other project is refused until Resource Manager
// creates it.
func WithGCPProjects(ids ...string) Option {
	return func(o *Options) {
		o.GCPProjects = append(o.GCPProjects, ids...)
	}
}

// WithTenancyOCID sets the OCI tenancy, which is also the root compartment.
func WithTenancyOCID(id string) Option {
	return func(o *Options) {
		o.TenancyOCID = id
	}
}

// WithCompartmentID sets the OCI compartment new resources default to.
func WithCompartmentID(id string) Option {
	return func(o *Options) {
		o.CompartmentID = id
	}
}

// WithRealm sets the OCI realm embedded in generated OCIDs.
func WithRealm(realm string) Option {
	return func(o *Options) {
		o.Realm = realm
	}
}
