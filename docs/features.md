# Features

Creating and deleting resources is the easy part of a cloud. Most bugs hide in what happens in between: an alarm that never fires, a message that arrives twice, a rule that blocks the database. CloudEmu copies that behavior too, and it adds a few things a real cloud doesn't have. You can make S3 fail for 30 seconds, or move the clock.

The CLI examples expect a running server (`cloudemu start`) and these settings:

```sh
export AWS_ENDPOINT_URL=http://localhost:4566 AWS_ACCESS_KEY_ID=test AWS_SECRET_ACCESS_KEY=test AWS_DEFAULT_REGION=us-east-1
```

## Metrics and alarms

Launch an instance and it has metrics, as if it had been running for a few minutes:

```sh
aws ec2 run-instances --image-id ami-12345678 --instance-type t2.micro
aws cloudwatch list-metrics --namespace AWS/EC2
```

You get CPU, network and disk values. They are made up but steady: 25 percent CPU while the machine runs, 0 when you stop it. Azure VMs and Compute Engine instances do the same in Azure Monitor and Cloud Monitoring. Most other services publish metrics as well when you use them.

Alarms work. This one fires a moment after you push the value:

```sh
aws cloudwatch put-metric-alarm --alarm-name queue-too-long \
  --namespace MyApp --metric-name QueueLength --statistic Maximum \
  --period 60 --evaluation-periods 1 \
  --threshold 100 --comparison-operator GreaterThanThreshold

aws cloudwatch put-metric-data --namespace MyApp --metric-name QueueLength --value 250
aws cloudwatch describe-alarms --query 'MetricAlarms[0].StateValue'     # "ALARM"
```

The alarm then runs its actions, for example an SNS topic that sends to a queue. The change is in the alarm history. Alarms are checked when a new value arrives and once a second (`--tick-interval`).

[Metric names](#metric-names) and [anomaly bands](#anomaly-bands) are at the end of this page.

## Make calls fail

What does your app do when S3 is down, or when a call suddenly takes five seconds? Try it:

```sh
cloudemu chaos apply --scenario outage --native s3 --duration 30s
```

For the next 30 seconds every S3 call gets "service unavailable". Then S3 works again by itself. There are four scenarios:

- `outage`: every call returns `Unavailable`.
- `latency --latency 200ms`: every call takes that much longer.
- `failure --rate 0.2`: one call in five returns `Unavailable`.
- `throttle --rps 10`: more than ten calls a second, and the rest return `Throttled`.

`cloudemu chaos list` shows what is running. `cloudemu chaos stop c-1` ends one of them, and without an id all of them.

For one precise fault that stays until you take it away, use `inject`:

```sh
cloudemu inject set --native s3 --operation PutObject --code Throttled
aws s3api put-object --bucket photos --key cat.jpg
# An error occurred (SlowDown) when calling the PutObject operation

cloudemu inject list
cloudemu inject clear --native s3     # or every rule without a filter
```

If the call seems to hang for a moment, that's the AWS CLI. It retries throttled calls before it gives up, as it would against the real S3.

By default the rule hits every matching call. To test your retries, fail only the first three with `--policy countdown --n 3`. `--policy nth --n 3` fails every third call, and `--policy probabilistic --p 0.5` about half of them.

**Which calls?** Both tools take the same filters. Give at least one.

- `--cloud`: `aws`, `azure`, `gcp`, `oci`, `openshift` or `kubernetes`
- `--service`: the kind of service, with the same name in every cloud, such as `storage`, `compute`, `database` or `messagequeue`
- `--native`: the name in one cloud, such as `s3`, `blobstorage` or `gcs`

`inject` also takes `--operation`. This is the name of the Go method behind the API call, and that isn't always the name in the API. For example, S3 `CreateBucket` is `CreateBucketWithOptions`, and DynamoDB `PutItem` is `PutItemConditional`. If a rule doesn't hit, leave the operation out.

**With `serve` or Docker**, use HTTP. It works on the port of every cloud, and the fields have the names of the flags:

```sh
curl -X POST http://localhost:4566/_cloudemu/chaos \
  -d '{"scenario":"latency","cloud":"gcp","service":"storage","latency":"200ms","duration":"30s"}'
curl http://localhost:4566/_cloudemu/chaos                    # list
curl -X DELETE http://localhost:4566/_cloudemu/chaos/c-1      # stop, or all without the id

curl -X POST http://localhost:4566/_cloudemu/inject \
  -d '{"native":"s3","operation":"PutObject","code":"Throttled","message":"slow down","policy":{"type":"nth","n":3}}'
curl http://localhost:4566/_cloudemu/inject
curl -X DELETE 'http://localhost:4566/_cloudemu/inject?native=s3&operation=PutObject'
```

`code` can be `NotFound`, `AlreadyExists`, `InvalidArgument`, `FailedPrecondition`, `PermissionDenied`, `Throttled`, `Internal`, `Unimplemented`, `ResourceExhausted`, `Unavailable`, `Unauthenticated` or `Aborted`.

Good to know:

- A reset clears all rules and scenarios. A snapshot doesn't contain them, and loading one doesn't touch them.
- When several rules match a call, the oldest one that fires wins. Setting the same rule again replaces it.
- The error arrives in the format your SDK expects. Some services still send a plain 500 where the real cloud would send a more specific status.
- Calls that services make to each other are never hit. With a KMS outage your own KMS calls fail, but S3 can still encrypt an object with a KMS key.
- You can't break calls to the Kubernetes API itself, nor a few parts such as Azure resource groups.

[From Go](#watch-slow-down-or-break-your-calls-from-go) you can do the same.

## Can A reach B?

You set up a VPC, two machines and a security group. Will the web server reach the database? Ask before you deploy anything:

```
$ cloudemu net can-connect i-web i-db --port 5432
NO: no ingress rule allows tcp:5432 from 10.0.1.4
```

CloudEmu reads the networks, rules and machines you have right now, and works out the answer. It sends no packets. Both machines have to be running, and in the same network or in two that are peered. Then the rules of the cloud decide:

- **AWS** has security groups. Between two subnets the network ACLs count too, and they also have to let the answer back.
- **Azure** has network security groups on the network interface and on the subnet. Without any group, everything may pass.
- **Google Cloud** has firewall rules and network firewall policies, in order of priority. Policies of a folder or an organization don't count here.
- **OCI** has security lists and network security groups. One rule that allows is enough.

The default rules of each cloud count as well. Route tables don't. To look at those, use `trace`:

```sh
cloudemu net trace i-web 8.8.8.8
```

It shows where the route table of the machine's subnet sends the traffic: to an internet gateway, a NAT gateway, a peering, or nowhere. It stops there and doesn't follow the traffic into the other VPC.

`can-connect` checks `tcp` unless you say `--protocol udp`, `icmp` or `-1` for all. `--json` gives you JSON for a script. With `serve` or Docker, ask over HTTP:

```sh
curl "http://127.0.0.1:4566/_cloudemu/net/can-connect?from=i-web&to=i-db&port=5432"
```

From Go, use `github.com/stackshy/cloudemu/v2/features/topology`:

```go
engine := topology.New(cloud.EC2, cloud.VPC, cloud.Route53)

result, err := engine.CanConnect(ctx, topology.ConnectivityQuery{
	SrcInstanceID: web.ID, DstInstanceID: db.ID, Protocol: "tcp", Port: 5432,
})
// result.Allowed, result.Reason, result.Path, and the rules that decided in SGVerdict and ACLVerdict

hops, err := engine.TraceRoute(ctx, web.ID, "8.8.8.8")                                  // where does the route table send this?
sg, err := engine.EvaluateSecurityGroups(ctx, "sg-web", "sg-db", 5432, "tcp")           // would these two groups allow it?
acl, err := engine.EvaluateNetworkACL(ctx, "acl-1", "10.0.1.5", "10.0.2.9", 5432, "tcp", true) // true is incoming
ips, err := engine.Resolve(ctx, "api.example.com")                                      // A, AAAA and CNAME in your zones
```

For Azure pass `cloud.VirtualMachines, cloud.VNet, cloud.DNS`, and for GCP `cloud.GCE, cloud.VPC, cloud.CloudDNS`.

`EvaluateSecurityGroups` knows no addresses, so only a rule that names the other group or `0.0.0.0/0` counts. A rule for `10.0.0.0/16` doesn't. Use `CanConnect` for those. `EvaluateNetworkACL` goes through the rules by number, and the first match wins. If none matches, the traffic is denied and `RuleNumber` is -1.

## What would this cost?

```console
$ cloudemu cost
PROVIDER/SERVICE         EST. MONTHLY
aws/compute                        $9.11
TOTAL                              $9.11
note: rough estimate of always-on resources and stored objects; requests, DB throughput and data transfer are excluded
```

This adds up what your resources would cost in a month of 730 hours. It's good for spotting that your Terraform starts six NAT gateways, and no replacement for the real bill. `--json` prints every resource with its price, and `/_cloudemu/cost` has the same numbers.

It prices machines and database instances by type, Kubernetes control planes, unused public IPs, disks by type and size, and stored objects by size and storage class. Load balancers and NAT gateways have flat rates. OCI machines are priced by OCPU and memory. The prices are typical on-demand prices built into CloudEmu, differ per region and are good to about two digits. Free tiers are not in it.

FinOps tools can read costs through the APIs they already use: Cost Explorer, Savings Plans and Service Quotas on AWS, Cost Management on Azure, and Cloud Billing on GCP.

In Go, `cost.Estimate` (in `services/cost`) gives you the same list. There is also `cost.New()`, a small calculator for calls. It doesn't watch your calls, so you tell it what happened:

```go
tracker := cost.New()
tracker.Record("storage", "PutObject", 100)
tracker.SetRate("compute", "RunInstances", 0.0464)
fmt.Println(tracker.TotalCost(), tracker.CostByService())
```

## Find everything

What did that Terraform run create? The clouds have their own search APIs for this, and they work here. On AWS you can use Resource Explorer or the Resource Groups Tagging API, on Azure Resource Graph, and on GCP Cloud Asset Inventory. For example:

```sh
aws resourcegroupstaggingapi get-resources
```

They all read the same list, which covers compute, networks, storage, databases, functions, clusters, queues, secrets and much more. A tag you set through one API shows up everywhere.

In Go, each provider has the list as `ResourceDiscovery`. `ListAll(ctx)` returns everything, `SearchByTag(ctx, "env", "prod")` finds a tag, and `List` filters by service, type, region and tags. `TagResourceByARN` and `UntagResourceByARN` change tags.

## Record and replay

CloudEmu can write down every request and answer, and play them back later without any state behind it:

```sh
cloudemu serve --vcr record --vcr-cassette ./session.json    # use it, then stop it
cloudemu serve --vcr replay --vcr-cassette ./session.json    # same answers again
```

A request that isn't in the recording gets a 501. Add `--vcr-strict=false` and CloudEmu answers it itself. The recording is written when the server stops.

## Queues, databases and quotas

**Duplicates.** Send the same message to a FIFO queue twice within five minutes and it is stored once. The second call returns the ID of the first message.

**Dead letters.** Give a queue a dead-letter queue and a `maxReceiveCount`, and a message that was received too often without being deleted moves over.

**Queries.** DynamoDB, Firestore and Cosmos DB understand their own query languages, so you send the same expressions as in production.

- **DynamoDB** has key conditions, filters, conditional writes, projections and update expressions, with number, string and binary sets.
- **Firestore** has structured queries with all field operators, `AND` and `OR`, ordering, cursors and field selection.
- **Cosmos DB** has SQL with `WHERE`, `ORDER BY`, `OFFSET`/`LIMIT`, `DISTINCT`, `TOP`, `SELECT VALUE` and `COUNT`, `SUM`, `AVG`, `MIN` and `MAX`. It has no `JOIN`, no spatial functions and no user-defined functions.

Secondary indexes, transactions, time to live and change streams work too.

**Quotas.** AWS Service Quotas lists the usual limits, and you can ask for more. Nobody approves the request, so it stays `PENDING`. To change a value from Go, call `aws.ServiceQuotas.SetQuotaValue(service, code, value)`. CloudEmu reports quotas but never enforces them.

## From Go

### Move the clock

Nobody wants to wait five minutes in a test. Everything in CloudEmu that depends on time asks one clock, and you can bring your own:

```go
clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
aws := cloudemu.NewAWS(config.WithClock(clock))

aws.SQS.SendMessage(ctx, msg)   // stored
aws.SQS.SendMessage(ctx, msg)   // a duplicate, dropped

clock.Advance(6 * time.Minute)
aws.SQS.SendMessage(ctx, msg)   // the five minutes are over, stored again
```

It also controls alarms, metric timestamps, time to live and every `CreatedAt`.

### Watch, slow down or break your calls from Go

You can put interceptors in front of every service. They see each call, whether it comes from Go or from an SDK through the server.

```go
clock := config.RealClock{}
rec := recorder.New(clock)            // remembers every call
col := metrics.NewCollector(clock)    // counts calls, errors and duration
lim := ratelimit.New(100, 10, clock)  // 100 requests a second, 10 at once
inj := inject.NewInjector()           // makes single calls fail
eng := chaos.New(clock)               // outages that end by themselves
defer eng.Stop()

aws := cloudemu.NewAWS(config.WithInterceptors(rec, col, lim, inj, eng))

// Every 5th GetObject is throttled.
inj.Set(inject.Rule{Service: "storage", Operation: "GetObject"},
    cerrors.New(cerrors.Throttled, "slow down"), inject.NewNthCall(5))

aws.S3.PutObject(ctx, "photos", "cat.jpg", data, "image/jpeg", nil)

rec.CallCountFor("storage", "PutObject")                                   // 1
metrics.NewQuery(col).ByName("calls_total").ByLabel("native", "s3").Count() // 1

// All of S3 is down for five seconds.
outage := eng.Apply(chaos.Only(chaos.Filter{Native: "s3"},
    chaos.ServiceOutage("storage", 5*time.Second)))
err := aws.S3.CreateBucket(ctx, "more")      // fails
errors.Is(err, chaos.ErrChaosInjected)       // true
outage.Stop()                                // don't wait for the end
```

(`cerrors` is `github.com/stackshy/cloudemu/v2/errors`. The other packages are in `features/`.)

The order of the list doesn't matter. The recorder always sees what the caller sees, injected errors included.

A rule of the injector matches on `Cloud`, `Service` (`storage`), `Native` (`s3`) and `Operation` (the Go method). An empty field matches everything. `inject.Always{}` fails all matching calls, `inject.NewCountdown(3)` only the first three, and `inject.NewProbabilistic(0.1)` about one in ten.

The chaos scenarios are `ServiceOutage(svc, duration)`, `LatencySpike(svc, extra, duration)`, `ProbabilisticFailure(svc, op, err, p, duration)` and `Throttle(svc, op, qps, duration)`. An empty `svc` or `op` matches all. `Only` limits a scenario to some of the calls. `Composite(scenarios...)` runs several at once: delays add up, and the first error wins. With a `config.FakeClock` you decide when an outage is over, and delays don't really wait. `eng.Recorded()` lists the calls that were hit (the last 100,000), and `eng.Reset()` clears that list.

`config.WithLatency(20 * time.Millisecond)` makes every call from Go slower. For a server, use `cloudemu serve --latency 20ms`.

---

The rest of this page is for looking things up.

## Metric names

Virtual machines publish these. A launch gives each one five values, one minute apart. Starting, stopping, rebooting and terminating add one more. While a machine runs, CPU is 25 (0.25 on GCP), network 1024 in and 512 out, and disk 100 reads and 50 writes. A stopped machine reports 0.

- AWS, namespace `AWS/EC2`, by `InstanceId`: `CPUUtilization`, `NetworkIn`, `NetworkOut`, `DiskReadOps` and `DiskWriteOps`.
- Azure, namespace `Microsoft.Compute/virtualMachines`, by `resourceId`: `Percentage CPU`, `Network In Total`, `Network Out Total`, `Disk Read Operations/Sec` and `Disk Write Operations/Sec`.
- GCP, `compute.googleapis.com`, by `instance_id`: `instance/cpu/utilization`, `instance/network/received_bytes_count`, `instance/network/sent_bytes_count`, `instance/disk/read_ops_count` and `instance/disk/write_ops_count`.

Some other AWS services publish these:

- `AWS/DynamoDB`, by `TableName`: `ConsumedReadCapacityUnits` and `ConsumedWriteCapacityUnits`. By `TableName` and `Operation`: `SuccessfulRequestLatency` and `ReturnedItemCount`.
- `AWS/Lambda`, by `FunctionName`: `Invocations`, `Errors`, `Throttles`, `ConcurrentExecutions` and `Duration`.
- `AWS/ECR`, by `RepositoryName`: `RepositoryPullCount`. A push publishes nothing, as on AWS.
- `AWS/Kinesis`, by `StreamName`: `IncomingBytes`, `IncomingRecords` and everything that starts with `PutRecord.`, `PutRecords.` or `GetRecords.`.
- `AWS/States`, by `StateMachineArn`: `ExecutionsStarted`, `ExecutionsSucceeded`, `ExecutionsFailed`, `ExecutionsAborted`, `ExecutionsTimedOut` and `ExecutionTime`.
- `AWS/ApiGateway`, by `ApiName`, alone or with `Stage`: `Count`, `4XXError`, `5XXError`, `Latency` and `IntegrationLatency`.
- `AWS/Athena`, by `QueryState`, `QueryType` and `WorkGroup`: `TotalExecutionTime`, `EngineExecutionTime` and `ProcessedBytes`, if the workgroup publishes metrics.

## Anomaly bands

A CloudWatch alarm can compare a metric with `ANOMALY_DETECTION_BAND(m1, k)`. AWS trains a model for this. CloudEmu does something simpler: the band is the average of the last two weeks, plus and minus `k` standard deviations (2 if you leave it out).

A value needs at least 3 earlier ones. Until then there is no band, and the alarm treats the period as missing data. There are no seasons and no trends: `MetricTimezone` and `PeriodicSpikes` are stored but change nothing. `ExcludedTimeRanges` is respected.

A detector is `PENDING_TRAINING` until its metric has values in 3 different minutes, then `TRAINED`. When its values are older than two weeks, it reports `TRAINED_INSUFFICIENT_DATA`.
