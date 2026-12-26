# OCI Service Conventions

The contract every OCI service implementation follows. One service per branch,
one PR to `development`. Read this before writing a service; it exists so
seventeen independently-built services come out looking like one codebase.

The foundation this builds on (`config` identity, `internal/idgen` OCIDs,
`scope.Compartment`, `server/wire/ocirest`, `internal/ociwork`, the
`Provider` and `Drivers` bundles) is already on `development`. Do not modify it
without saying so in your PR, because every other service depends on it.

## Scope of one branch

| Branch | Adds |
|---|---|
| `feat/oci-<service>` | `providers/oci/<service>/` and `server/oci/<service>/` |

Assign your slot in `providers/oci/oci.go` `New()` and `server/oci/oci.go`
`New()`, and map it in `server/oci/from_provider.go`. The struct fields already
exist: fill them in, do not restructure them. Those three one-line edits are
the only shared files a service branch touches.

## The three layers

A service implements the portable driver interface that already exists in
`services/<name>/driver`. Do not define a new driver interface, and do not add
an OCI-only one to that package: `coveragegen` renders every interface it finds
under `services/<svc>/driver` against every provider implementing the service,
so anything OCI-specific placed there is documented as an AWS, Azure and GCP
capability too.

| Layer | Path | Contains |
|---|---|---|
| Provider mock | `providers/oci/<service>/` | `Mock` over `memstore.Store[V]`, implements the driver; OCI-only value types |
| Wire handler | `server/oci/<service>/` | `Routes`/`ServeHTTP`, speaks OCI REST; the `Extras` capability interface |

Start the mock with a compile-time interface check, as every other provider does:

```go
var _ driver.Bucket = (*Mock)(nil)
```

### OCI-only capabilities

What OCI needs and the portable interface cannot express goes consumer-side:
declare an `Extras` interface in `server/oci/<service>`, put its value types in
`providers/oci/<service>`, and have the handler discover it by type assertion,
serving `501` when the wired driver does not satisfy it. `server/oci/vcn` is the
reference; `server/oci/monitoring` and `server/oci/identity` follow it, the
latter with one interface per resource family. The compile-time check that the
mock satisfies the interface lives in the handler's test, where the import
direction allows it:

```go
var _ ocivcn.Extras = (*vcnprovider.Mock)(nil)
```

Importing the provider package from the handler for those types is the
established shape; `server/azure/aks` and `server/gcp/gke` do the same.

## Identity

Read identity off `*config.Options`. Never hard-code a tenancy, compartment or
realm.

| Field | Meaning |
|---|---|
| `o.TenancyOCID` | Root compartment |
| `o.CompartmentID` | Where a resource lands when the caller names none |
| `o.Realm` | `oc1` commercial, `oc2`/`oc3` government |
| `o.OCIRegion()` | Region, substituting an OCI region for the AWS default |

Use `o.OCIRegion()`, not `o.Region`. The latter defaults to `us-east-1`, which
is not an OCI region and mints OCIDs with a nonsense region code.

## OCIDs

Generate every identifier with `idgen`, never by hand.

```go
idgen.OCID("instance", o.Realm, o.OCIRegion())  // ocid1.instance.oc1.iad.aaaaaaaa…
idgen.GlobalOCID("compartment", o.Realm)        // ocid1.compartment.oc1..aaaaaaaa…
```

Identity resources (compartments, users, groups, policies, dynamic groups)
are region-agnostic and use `GlobalOCID`. Everything else is region-scoped.
The resource type segment is the lowercase OCI resource name (`instance`,
`vcn`, `subnet`, `bucket`, `vault`, `cluster`).

## Compartments

`compartmentId` is required on nearly every OCI list call. Record it at create
time and filter lists by it:

```go
scope.Scope{Compartment: compartmentID}
```

Matching is exact. Real OCI only descends the compartment tree when the caller
passes `compartmentIdInSubtree=true`. Handlers get the parameter with
`ocirest.RequireCompartmentID(w, r)`, which writes the 400 for you when it is
missing. Use it on every list endpoint; do not fall back to listing across all
compartments, which real OCI never does.

## Wire handlers

Use `server/wire/ocirest` for everything that touches the response:

| Helper | Use |
|---|---|
| `WriteJSON(w, r, status, v)` | Success. Stamps `opc-request-id` |
| `WriteDriverError(w, r, err)` | Driver errors. Maps the canonical code to OCI's status and code |
| `WriteError(w, r, status, code, msg)` | Errors raised in the handler itself |
| `DecodeJSON(w, r, &v)` | Request bodies. Returns false once it has written the 400 |
| `RequireCompartmentID(w, r)` | The required list parameter |
| `Limit(r)` / `Page(r)` / `SetNextPage(w, tok)` | Pagination. `Limit` caps at `MaxLimit` |
| `AcceptWorkRequest(w, r)` | Async mutations |

The write helpers take the `*http.Request` so they can echo the caller's
`opc-request-id`, which SDKs and logs correlate on, and mint one only when the
caller sent none. Pass the request through; do not pass nil.

Never write an error body by hand. `WriteDriverError` is what keeps
`NotFound` and `PermissionDenied` collapsing into the single
`404 NotAuthorizedOrNotFound` that real OCI returns, so callers cannot probe
across a compartment boundary.

Do not verify request signatures. No provider in this repo authenticates, and
the OCI SDK's signing is ignored the same way.

### Routes

Declare the narrowest routes that identify your service, by path template where
one can say it. The router takes the most specific route, and building the
server fails when two routes declare the same keys. A broad `Owns` predicate
still swallows another service's traffic. If your paths overlap another
service's, say so in the `Drivers` field comment. The GCP bundle
does this for AlloyDB and GKE.

## Work requests

Mutations that are asynchronous in real OCI return `202` with an
`opc-work-request-id` header. Mark the provider method and describe its work
request; the interceptor chain records it once the call succeeds:

```go
// CreateVolume creates a block volume.
//
//cloudemu:operation workrequest
func (m *Mock) CreateVolume(ctx context.Context, cfg driver.VolumeConfig) (*driver.VolumeInfo, error) {

func (m *Mock) createVolumeOperation(_ context.Context, _ driver.VolumeConfig, out *driver.VolumeInfo) (opdriver.Start, bool) {
    return ociwork.Request(m.opts, "compute", m.Scope(out.ID).Compartment, "CREATE_VOLUME",
        opdriver.Resource{Type: "volume", ID: out.ID, Action: ociwork.Created}), true
}
```

Run `go generate ./...` after adding a marker. The handler only stamps the
header:

```go
ocirest.AcceptWorkRequest(w, r)
ocirest.WriteJSON(w, r, http.StatusAccepted, nil)
```

Every CloudEmu mutation completes synchronously, so the request is already
`SUCCEEDED` when the waiter first polls. The envelope exists to satisfy SDK
waiters and to carry the created resource's OCID back to them. The shared
poller is registered ahead of every service handler; do not serve
`/workRequests` yourself.

## Metrics

If the service produces metrics, give the mock a `SetMonitoring` method:

```go
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) { m.mon = mon }
```

`providers/oci.New` finds it by type assertion and wires it. Add the service to
the slice in `wireMonitoring` if it belongs there.

## Errors

Return `errors.New(errors.<Code>, msg)` / `errors.Newf` from drivers. Use the
canonical codes; the wire layer maps them. Do not return OCI error strings
from a driver; the driver is provider-agnostic and the same code path serves
the portable API.

## Comments

Match the density of the file next to yours. Struct fields are usually bare;
where a comment earns its place it is one or two lines stating a fact. Type and
function doc comments are typically a single sentence. No multi-paragraph
rationale blocks, no embedded code samples in doc comments.

## Tests

`go build ./... && go test ./...` and `golangci-lint run` must be clean before
the PR. Table-driven tests with `testify`, matching the existing files.

Cover, at minimum:

- Driver CRUD, including the not-found and already-exists paths
- Compartment filtering: a resource in another compartment must not list
- OCID shape for each resource type the service mints
- Handler routing: what the routes claim and, importantly, what they do not
- The wire response for one success and one error per operation family

An SDK-compat test using `github.com/oracle/oci-go-sdk` against
`httptest.NewServer` is the strongest evidence the handler is right. Add one
where the SDK makes it practical.

## Definition of done

- [ ] Driver interface fully implemented, compile-time check present
- [ ] Wire handler registered in `server/oci/oci.go`
- [ ] Slot assigned in `providers/oci/oci.go` and `server/oci/from_provider.go`
- [ ] `go build ./...` clean
- [ ] `go test ./...` clean (the whole suite, not just your package)
- [ ] `golangci-lint run` clean for the packages you touched
- [ ] Operations added to `docs/services.md`
