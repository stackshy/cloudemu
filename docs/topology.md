# Network Topology Simulation

## What It Is

The topology engine is a network simulation layer on top of the compute, networking and DNS backends. It reads their current state (VPCs, subnets, security groups, route tables, network ACLs, peering connections, NAT gateways, internet gateways and DNS records) and answers reachability questions such as "Can instance A talk to instance B on port 443?" or "What path does a packet take from this subnet to the internet?" You can use it in integration tests to check a network design without deploying anything.

## Why it exists

A plain CRUD emulator lets you create a VPC and list it back, but it doesn't know that two instances in different VPCs can't reach each other without a peering connection. The topology engine evaluates security group rules, network ACLs, route tables and peering state, so tests can catch a misconfigured security group, a missing route or a broken peering connection before the code reaches a real cloud.

## Architecture

```
┌──────────────────────────────────────────────────┐
│               Topology Engine                    │
│                                                  │
│   CanConnect()   TraceRoute()   Resolve()        │
│   EvaluateSecurityGroups()  EvaluateNetworkACL() │
└──────┬──────────────┬──────────────┬─────────────┘
       │              │              │
       ▼              ▼              ▼
  ┌─────────┐   ┌──────────┐   ┌─────────┐
  │ Compute │   │Networking│   │   DNS   │
  │ Driver  │   │  Driver  │   │ Driver  │
  └─────────┘   └──────────┘   └─────────┘
       │              │              │
       ▼              ▼              ▼
  ┌─────────┐   ┌──────────┐   ┌─────────┐
  │  EC2 /  │   │ VPC/VNet │   │Route53/ │
  │  GCE /  │   │  /GCPVPC │   │AzureDNS/│
  │  VMs    │   │          │   │CloudDNS │
  └─────────┘   └──────────┘   └─────────┘
```

The topology engine does not store its own state. It reads from the existing service backends on every call, so connectivity results always reflect the current configuration.

## CanConnect Flow

`CanConnect` determines whether traffic can flow between a source and destination.

Steps:

1. Resolve endpoints: look up the source and destination instances by ID, and ask the networking service where they are: VPC, subnet, peered networks and the groups they belong to.
2. Reachability: instances in different VPCs need an active peering connection between the two. Without one the result is unreachable.
3. Packet rules: the networking service returns the rules that apply to each instance, in layers and with the cloud's default rules. The engine checks the packet against the source's outbound rules and the destination's inbound rules.
4. Answer: layers that keep no state, such as an AWS network ACL, also have to let the answer back to the client's port.
5. Return result: if every check passes, the connection is allowed. The result says which rule allowed or denied the traffic.

| Cloud | Layers |
|---|---|
| AWS | the security groups, then the network ACL of the subnet, which does not see traffic inside the subnet |
| Azure | the network security group of the interface and that of the subnet, both with the six default rules. No group means no restriction |
| GCP | the VPC firewall rules and the network firewall policies in the network's enforcement order, then the implied rules. Hierarchical policies of folders and organizations are not evaluated |
| OCI | the network security groups and security lists together: one rule that allows is enough |

## TraceRoute Flow

`TraceRoute` produces a hop-by-hop path from source to destination, similar to the `traceroute` command but evaluated against the virtual network topology.

Steps:

1. Start at the source: record the source instance, its subnet and its VPC.
2. Route table lookup: find the route table for the source subnet and pick the next hop for the destination IP (longest prefix match).
3. Gateways: if the route points to a NAT gateway, internet gateway or peering connection, record it as a hop and continue from the next network segment.
4. Cross VPC: if the route goes through a peering connection, switch to the peer VPC and evaluate its route table for the destination.
5. Destination: when the destination subnet is reached, record the final hop.
6. Return the trace: the ordered list of hops with their types (subnet, NAT gateway, internet gateway, peering connection, destination).

## API Reference

### CanConnect

Checks whether traffic can flow from source to destination on a given protocol and port.

```go
result, err := engine.CanConnect(ctx, topology.ConnectivityQuery{
    SrcInstanceID: "i-abc123",
    DstInstanceID: "i-def456",
    Protocol:      "tcp", // "tcp", "udp", "icmp", or "-1" for all
    Port:          443,
})
// result.Allowed    -- bool
// result.Reason     -- string explaining why allowed/denied
// result.Path       -- []RouteHop, the network path that was walked
// result.SGVerdict  -- TrafficVerdict from the security-group evaluation
// result.ACLVerdict -- *ACLVerdict from the network-ACL evaluation (nil if not reached)
```

### TraceRoute

Produces a hop-by-hop path from a source instance to a destination IP.

```go
hops, err := engine.TraceRoute(ctx, "i-abc123", "10.0.2.50")
// hops -- []RouteHop with Type, ResourceID, and Detail
```

### Resolve

Resolves a DNS name to IP addresses using the emulated DNS service.

```go
ips, err := engine.Resolve(ctx, "api.example.com")
// ips -- []string{"10.0.1.50", "10.0.1.51"}
```

### EvaluateSecurityGroups

Evaluates whether traffic is allowed between a source and destination security
group on a given port and protocol.

```go
verdict, err := engine.EvaluateSecurityGroups(ctx, "sg-src", "sg-dst", 443, "tcp")
// verdict.Allowed      -- bool
// verdict.IngressMatch -- *RuleMatch (the destination-group rule that matched)
// verdict.EgressMatch  -- *RuleMatch (the source-group rule that matched)
// verdict.Reason       -- string
```

### EvaluateNetworkACL

Evaluates a network ACL against a specific traffic pattern. Rules are evaluated
in order, first match wins.

```go
verdict, err := engine.EvaluateNetworkACL(ctx, "acl-abc123", "10.0.1.5", "10.0.2.9", 443, "tcp", true /* ingress */)
// verdict.Allowed    -- bool
// verdict.RuleNumber -- int, the ACL rule that decided
// verdict.Action     -- "allow" or "deny"
// verdict.Reason     -- string
```

## Result Types

### ConnectivityResult (from `CanConnect`)

| Field | Type | Description |
|-------|------|-------------|
| `Allowed` | `bool` | Whether the connection is permitted |
| `Reason` | `string` | Human-readable explanation |
| `Path` | `[]RouteHop` | Ordered network path that was walked |
| `SGVerdict` | `TrafficVerdict` | Security-group evaluation result |
| `ACLVerdict` | `*ACLVerdict` | Network-ACL evaluation result (nil when not reached) |

### RouteHop (path element, also returned by `TraceRoute`)

| Field | Type | Description |
|-------|------|-------------|
| `Type` | `string` | `"instance"`, `"subnet"`, `"route-table"`, `"gateway"`, `"nat-gateway"`, `"peering"`, `"local"` |
| `ResourceID` | `string` | Resource ID of the hop |
| `Detail` | `string` | Human-readable label |

### TrafficVerdict (from `EvaluateSecurityGroups`)

| Field | Type | Description |
|-------|------|-------------|
| `Allowed` | `bool` | Whether the security groups permit the traffic |
| `IngressMatch` | `*RuleMatch` | Destination-group rule that matched (nil if none) |
| `EgressMatch` | `*RuleMatch` | Source-group rule that matched (nil if none) |
| `Reason` | `string` | Human-readable explanation |

### ACLVerdict (from `EvaluateNetworkACL`)

| Field | Type | Description |
|-------|------|-------------|
| `Allowed` | `bool` | Whether the ACL permits the traffic |
| `RuleNumber` | `int` | The ACL rule number that decided |
| `Action` | `string` | `"allow"` or `"deny"` |
| `Reason` | `string` | Human-readable explanation |
