# Features

Creating and deleting resources is the easy part of a cloud. Most bugs hide in what happens in between: an alarm that never fires, a message that arrives twice, a policy that denies too much. CloudEmu copies that behavior too, and it adds a few things a real cloud doesn't have, such as a clock you can move.

The CLI examples expect a running server (`cloudemu start`) and these settings:

```sh
export AWS_ENDPOINT_URL=http://localhost:4566 AWS_ACCESS_KEY_ID=test AWS_SECRET_ACCESS_KEY=test AWS_DEFAULT_REGION=us-east-1
```

<a id="1-auto-metric-generation"></a>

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

## Permissions

CloudEmu reads real IAM policy documents. A `Deny` beats an `Allow`, no match means no, and `*` and `?` work as wildcards. From Go you can ask directly:

```go
ok, err := aws.IAM.CheckPermission(ctx, "user1", "s3:DeleteObject", "arn:aws:s3:::my-bucket/file.txt")
```

By default the server lets everybody in and checks nothing. Start it with `--enforce-auth` to have policies applied to real requests. [Auth and IAM](auth.md) shows how.

## Queues

**Duplicates.** Send the same message to a FIFO queue twice within five minutes and it is stored once. The second call returns the ID of the first message.

**Dead letters.** Give a queue a dead-letter queue and a limit, and a message that was received too often without being deleted moves over:

```go
dlq, _ := aws.SQS.CreateQueue(ctx, driver.QueueConfig{Name: "orders-dlq"})

aws.SQS.CreateQueue(ctx, driver.QueueConfig{
    Name: "orders",
    DeadLetterQueue: &driver.DeadLetterConfig{
        TargetQueueURL:  dlq.URL,
        MaxReceiveCount: 3,
    },
})
```

## Databases

DynamoDB, Firestore and Cosmos DB understand their own query languages, so you send the same expressions as in production.

- **DynamoDB** has key conditions, filters, conditional writes, projections and update expressions, with number, string and binary sets.
- **Firestore** has structured queries with all field operators, `AND` and `OR`, ordering, cursors and field selection.
- **Cosmos DB** has SQL with `WHERE`, `ORDER BY`, `OFFSET`/`LIMIT`, `DISTINCT`, `TOP`, `SELECT VALUE` and `COUNT`, `SUM`, `AVG`, `MIN` and `MAX`.

Secondary indexes, transactions, time to live and change streams work too. A DynamoDB item whose time is up disappears from reads. It isn't deleted, so you won't see it in the stream.

<a id="7-cost-tracking"></a>

## What would this cost?

```console
$ cloudemu cost
PROVIDER/SERVICE         EST. MONTHLY
aws/compute                        $9.11
TOTAL                              $9.11
note: rough estimate of always-on resources and stored objects; requests, DB throughput and data transfer are excluded
```

This looks at the resources that exist and adds up rough list prices. It's good for spotting that your Terraform starts six NAT gateways, and no replacement for the real bill. The same numbers are at `/_cloudemu/cost`.

FinOps tools can read costs through the APIs they already use: Cost Explorer, Savings Plans and Service Quotas on AWS, Cost Management on Azure, and Cloud Billing on GCP.

In Go, `cost.Estimate` gives you the same list. There is also `cost.New()`, a small calculator for calls. It doesn't watch your calls, so you tell it what happened:

```go
tracker := cost.New()
tracker.Record("storage", "PutObject", 100)
tracker.SetRate("compute", "RunInstances", 0.0464)
fmt.Println(tracker.TotalCost(), tracker.CostByService())
```

<a id="8-interceptors-recording-metrics-rate-limiting-error-injection"></a>

## Watch, slow down or break your calls

From Go you can put interceptors in front of every service. They see each call, whether it comes from Go or from an SDK through the server.

```go
clock := config.RealClock{}
rec := recorder.New(clock)            // remembers every call
col := metrics.NewCollector(clock)    // counts calls, errors and duration
lim := ratelimit.New(100, 10, clock)  // 100 requests a second, 10 at once
inj := inject.NewInjector()           // makes calls fail

aws := cloudemu.NewAWS(config.WithInterceptors(rec, col, lim, inj))

// Every 5th GetObject is throttled.
inj.Set(inject.Rule{Service: "storage", Operation: "GetObject"},
    cerrors.New(cerrors.Throttled, "slow down"), inject.NewNthCall(5))

aws.S3.PutObject(ctx, "photos", "cat.jpg", data, "image/jpeg", nil)

rec.CallCountFor("storage", "PutObject")                                   // 1
metrics.NewQuery(col).ByName("calls_total").ByLabel("native", "s3").Count() // 1
```

(`cerrors` is `github.com/stackshy/cloudemu/v2/errors`. The other packages are in `features/`.)

A rule matches on `Cloud`, `Service` (`storage`), `Native` (`s3`) and `Operation` (the Go method). An empty field matches everything. Which of the matching calls fail is up to the policy.

`inject.NewNthCall(5)` fails every fifth call, as above. `inject.Always{}` fails all of them, `inject.NewCountdown(3)` only the first three, which is what you want to test a retry. `inject.NewProbabilistic(0.1)` fails about one in ten.

The order of the list doesn't matter. The recorder always sees what the caller sees, injected errors included. Calls that services make among themselves are not intercepted.

`config.WithLatency(20 * time.Millisecond)` makes every call from Go slower. For a server, use `cloudemu serve --latency 20ms`.

You don't need Go for any of the failures. [Chaos](chaos.md) does it from the command line and over HTTP, and has outages that end by themselves.

## Move the clock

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

## Find everything

What did that Terraform run create? The clouds have their own search APIs for this, and they work here.

On AWS you can use Resource Explorer or the Resource Groups Tagging API, on Azure Resource Graph, and on GCP Cloud Asset Inventory. For example:

```sh
aws resourcegroupstaggingapi get-resources
```

They all read the same list, which covers compute, networks, storage, databases, functions, clusters, queues, secrets and much more. A tag you set through one API shows up everywhere.

In Go, each provider has the list as `ResourceDiscovery`:

```go
all, _ := aws.ResourceDiscovery.ListAll(ctx)
prod, _ := aws.ResourceDiscovery.SearchByTag(ctx, "env", "prod")
```

`List` filters by service, type, region and tags. `TagResourceByARN` and `UntagResourceByARN` change tags.

## Record and replay

CloudEmu can write down every request and answer, and play them back later without any state behind it:

```sh
cloudemu serve --vcr record --vcr-cassette ./session.json    # use it, then stop it
cloudemu serve --vcr replay --vcr-cassette ./session.json    # same answers again
```

A request that isn't in the recording gets a 501. Add `--vcr-strict=false` and CloudEmu answers it itself. The recording is written when the server stops.

## Service quotas

AWS Service Quotas lists the usual limits, and you can ask for more. Nobody approves the request, so it stays `PENDING`. To change a value from Go, call `aws.ServiceQuotas.SetQuotaValue(service, code, value)`. CloudEmu reports quotas but never enforces them.

## Saved states

You can keep your resources over a restart, and save and load states by name while the server runs. See [Saving your state](persistence.md).

<a id="11-real-data-plane-engines-opt-in"></a>

## Real engines

Normally a database in CloudEmu is only a description of a database. If you want to run SQL against it, you can put a real Postgres or MySQL behind it. The same goes for Redis, for the code of your functions, for containers and for virtual machines. See [Real engines](real-engines.md).

---

The rest of this page is for looking things up.

## Metric names

Virtual machines publish these. A launch gives each one five values, one minute apart. Starting, stopping, rebooting and terminating add one more.

On AWS they are in the namespace `AWS/EC2`, and you find them by `InstanceId`:

```
CPUUtilization  NetworkIn  NetworkOut  DiskReadOps  DiskWriteOps
```

On Azure the namespace is `Microsoft.Compute/virtualMachines`, by `resourceId`:

```
Percentage CPU
Network In Total
Network Out Total
Disk Read Operations/Sec
Disk Write Operations/Sec
```

On GCP it is `compute.googleapis.com`, by `instance_id`:

```
instance/cpu/utilization
instance/network/received_bytes_count
instance/network/sent_bytes_count
instance/disk/read_ops_count
instance/disk/write_ops_count
```

While a machine runs, CPU is 25 (0.25 on GCP), network 1024 in and 512 out, and disk 100 reads and 50 writes. A stopped machine reports 0.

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
