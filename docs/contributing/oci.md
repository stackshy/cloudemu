# Adding an OCI service

OCI isn't complete yet. These services have a place reserved and no code: Functions, DNS, Load Balancer, Queue, Cache, Container Registry, Events and Database. This page is for you if you want to write one of them, or extend one that exists. It holds what is special about OCI. For everything else, read [adding an operation](../architecture.md#add-an-operation) and [structure and naming](../architecture.md#names).

A good service to copy from is VCN: `providers/oci/vcn` and `server/oci/vcn`.

## The steps

1. Write the provider in `providers/oci/<service>/`. It implements the interface in `services/<capability>/driver`, which is the same for all clouds.
2. Write the handler in `server/oci/<service>/`.
3. Run `go generate ./...`.
4. Create the provider in `New` in `providers/oci/oci.go`, and add the handler to `server/oci/oci.go`. The fields are there already, so just fill them.
5. Add the service to [the OCI part of Services](../services.md#oracle-cloud), with what it can't do.

Make one pull request per service. Leave the shared code alone, or say in the pull request why you had to change it.

## What only OCI has

Sometimes OCI needs something that the shared interface doesn't have, such as a compartment. Leave the shared interface alone and write a small one of your own, with its types, in `services/<capability>/driver/oci_<feature>.go`. The coverage pages list it for OCI only. Every method that does something takes a context first, so failures and delays reach it.

The handler asks the driver whether it has these methods, and answers `501` if not. If it needs several of the small interfaces, put them together in one called `Extras` next to the handler, which has no methods of its own:

```go
// in the test of the handler: the provider really has them
var _ ocivcn.Extras = (*vcnprovider.Mock)(nil)
```

## Who and where

Take the tenancy and the region from the options. Never write one into the code.

- `o.TenancyOCID` is the tenancy, which is also the root compartment.
- `o.CompartmentID` is where a resource goes if the caller doesn't say.
- `o.Realm` is `oc1` for the commercial cloud.
- `o.OCIRegion()` is the region. Don't use `o.Region`: it can be `us-east-1`, which OCI doesn't have.

Make an OCID with `idgen`:

```go
idgen.OCID("instance", o.Realm, o.OCIRegion())   // ocid1.instance.oc1.iad.aaaaaaaa...
idgen.GlobalOCID("compartment", o.Realm)         // ocid1.compartment.oc1..aaaaaaaa...
```

Compartments, users, groups and policies are global. Everything else belongs to a region.

## Compartments

Almost every list in OCI needs a `compartmentId`. Save it when the resource is created, and return only what is in exactly that compartment. Don't look into the ones below it, unless the caller sets `compartmentIdInSubtree`.

`ocirest.RequireCompartmentID(w, r)` reads the parameter and answers 400 if it isn't there. `ocirest.RequireCompartment` answers 404 for a compartment that doesn't exist.

## Writing the answer

Use `server/wire/ocirest` for every answer. It keeps the `opc-request-id` and turns an error into the one OCI would send. For example, "not found" and "not allowed" are both `404 NotAuthorizedOrNotFound`, so nobody can find out what exists.

Read the body of a request with `DecodeJSON`. If the body is broken, it answers 400 by itself and returns `false`. Answer with `WriteJSON` when all went well, with `WriteDriverError` when the provider returned an error, and with `WriteError` when the handler found the mistake itself.

For a list that comes in pages, use `Limit`, `Page` and `SetNextPage`. For a call that works in the background, use `AcceptWorkRequest`.

A provider returns the shared codes, as in `errors.New(errors.NotFound, ...)`. It knows nothing about the error names of OCI.

You don't check signatures. The server does that for every handler if somebody starts it with `--enforce-auth`.

Make your routes as narrow as you can. All OCI services share one port, so a route that is too wide takes the calls of another service. Two services with the same route stop the server from starting.

If OCI has something you didn't build, claim the path and answer `501` with a sentence about what is missing. That's kinder than a 404.

## Work requests

OCI does many things in the background. It answers `202` with an `opc-work-request-id`, and the SDK polls until the work is done. In CloudEmu the work is done already, so the first poll says `SUCCEEDED`.

Mark the method in the provider and describe the work next to it:

```go
// CreateVolume creates a block volume.
//
//cloudemu:operation workrequest
func (m *Mock) CreateVolume(ctx context.Context, cfg driver.VolumeConfig) (*driver.VolumeInfo, error)

func (m *Mock) createVolumeOperation(_ context.Context, _ driver.VolumeConfig, out *driver.VolumeInfo) (opdriver.Start, bool) {
    return ociwork.Request(m.opts, "compute", m.Scope(out.ID).Compartment, "CREATE_VOLUME",
        opdriver.Resource{Type: "volume", ID: out.ID, Action: ociwork.Created}), true
}
```

Then run `go generate ./...`. In the handler you add the header and answer:

```go
ocirest.AcceptWorkRequest(w, r)
ocirest.WriteJSON(w, r, http.StatusAccepted, nil)
```

The `/workRequests` paths are served for you.

## Metrics

If the service has metrics, write a `SetMonitoring` method and call it in `providers/oci/oci.go`, next to the others.

## Tests

Test the provider, and test the handler with the real `oci-go-sdk`. Don't forget:

- a resource in another compartment isn't in the list
- something that doesn't exist, and something that exists already
- the OCIDs have the right type in them
- which paths the handler takes, and which it leaves to others

Before you open the pull request, `go build ./...`, `go test ./...` and `golangci-lint run ./...` must be clean.
