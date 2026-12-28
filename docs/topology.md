# Can A reach B?

You set up a VPC, two machines and a security group. Will the web server reach the database? CloudEmu can tell you, before you deploy anything:

```
$ cloudemu net can-connect i-web i-db --port 5432
NO: no ingress rule allows tcp:5432 from 10.0.1.4
```

It reads the networks, rules and machines you have right now, and works out the answer. It sends no packets.

```
  i-web  --->  same VPC, or   --->  egress rules   --->  ingress rules  --->  i-db
               a peering?           of i-web             of i-db
                  |                     |                     |
                  no                    no                    no
                  v                     v                     v
                               NO, and the reason
```

Both machines have to be running.

The rules are those of the cloud you ask:

- **AWS** has security groups. Between two subnets the network ACLs count too, and they also have to let the answer back.
- **Azure** has network security groups on the network interface and on the subnet. Without any group, everything may pass.
- **Google Cloud** has firewall rules and network firewall policies, in order of priority. Policies of a folder or an organization don't count here.
- **OCI** has security lists and network security groups. One rule that allows is enough.

The default rules of each cloud count as well. Route tables don't. To look at routes, use `trace`.

## From the command line

Start the server with `cloudemu start`, then:

```sh
cloudemu net can-connect i-web i-db --port 5432
cloudemu net trace i-web 8.8.8.8
```

`trace` shows where the route table of the machine's subnet sends the traffic: to an internet gateway, a NAT gateway, a peering, or nowhere. It stops there and doesn't follow the traffic into the other VPC.

`--protocol` is `tcp` unless you say `udp`, `icmp` or `-1` for all. `--json` gives you JSON for a script.

A server that you didn't start with `cloudemu start` answers over HTTP:

```sh
curl "http://127.0.0.1:4566/_cloudemu/net/can-connect?from=i-web&to=i-db&port=5432"
```

## From Go

```go
engine := topology.New(cloud.EC2, cloud.VPC, cloud.Route53)

result, err := engine.CanConnect(ctx, topology.ConnectivityQuery{
	SrcInstanceID: web.ID,
	DstInstanceID: db.ID,
	Protocol:      "tcp",
	Port:          5432,
})
if !result.Allowed {
	t.Fatal(result.Reason)
}
```

The package is `github.com/stackshy/cloudemu/v2/features/topology`. For Azure pass `cloud.VirtualMachines, cloud.VNet, cloud.DNS`, and for GCP `cloud.GCE, cloud.VPC, cloud.CloudDNS`.

The engine can do four more things:

```go
// where does the route table send this?
hops, err := engine.TraceRoute(ctx, web.ID, "8.8.8.8")

// would these two security groups allow it?
verdict, err := engine.EvaluateSecurityGroups(ctx, "sg-web", "sg-db", 5432, "tcp")

// what does this network ACL say? true is for incoming traffic
acl, err := engine.EvaluateNetworkACL(ctx, "acl-1", "10.0.1.5", "10.0.2.9", 5432, "tcp", true)

// which addresses does this name have?
ips, err := engine.Resolve(ctx, "api.example.com")
```

## What comes back

**`CanConnect`** gives you `Allowed`, a `Reason` in words, the `Path`, and in `SGVerdict` the rules that decided. If a network ACL stopped the traffic, `ACLVerdict` says which rule it was.

**`TraceRoute`** and `Path` are lists of hops with a `Type`, a `ResourceID` and a `Detail`. The type is `instance`, `subnet`, `route-table`, `gateway`, `nat-gateway`, `peering`, `local` or `blocked`.

**`EvaluateSecurityGroups`** gives you `Allowed`, a `Reason`, and the rules that matched in `EgressMatch` and `IngressMatch`. It knows no addresses, so only a rule that names the other group or `0.0.0.0/0` counts. A rule for `10.0.0.0/16` doesn't. Use `CanConnect` for those.

**`EvaluateNetworkACL`** goes through the rules by number, and the first match wins. You get `Allowed`, `Action`, `RuleNumber` and `Reason`. If no rule matches, the traffic is denied and the number is -1.

**`Resolve`** finds A, AAAA and CNAME records in your DNS zones.
