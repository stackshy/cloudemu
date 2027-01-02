# Features

Creating a bucket is the easy part. The bugs hide in what comes after: the queue is down, the alarm never fires, the policy is wrong. Here you can try all of that without hurting anybody.

- [Break a service](#break-a-service)
- [Test an alarm](#test-an-alarm)
- [Test your IAM policies](#test-your-iam-policies)
- [Can A reach B?](#can-a-reach-b)
- [What would this cost?](#what-would-this-cost)
- [Move the clock](#move-the-clock)
- [Record and replay](#record-and-replay)

The examples need a running server (`cloudemu start`) and a terminal that [points at it](getting-started.md#2-put-a-file-into-s3).

## Break a service

What does your app do when S3 is down? Find out:

```sh
cloudemu chaos apply --scenario outage --native s3 --duration 30s
```

```
   your app --> S3 call --> [ outage, 30 seconds ] --> "service unavailable"
                                     |
                              30 seconds later
                                     |
   your app --> S3 call ------------------------> works again
```

- `--scenario` is what goes wrong: `outage`, `latency`, `failure` or `throttle`.
- `--native` is the service it happens to, by the name its cloud uses, such as `s3` or `gcs`.
- `--duration` is how long. After that it ends by itself.
- `--operation` picks one operation, such as `PutObject`. Leave it out and all calls of the service are hit.

`latency` also takes `--latency 200ms`, the extra time per call. `failure` takes `--rate 0.2`, so one call in five fails. `throttle` takes `--rps 10`, the calls per second that still pass.

To stop early, run `cloudemu chaos stop`.

For one exact error, use `inject`. It stays until you take it away:

```sh
cloudemu inject set --native s3 --operation PutObject --code Throttled --policy countdown --n 3
cloudemu inject clear --native s3
```

- `--operation` is the call that fails. Leave it out and all calls of the service fail. It's the name of our Go method, which can differ from the API. If nothing happens, leave it out.
- `--code` is the error, such as `Throttled`, `NotFound`, `PermissionDenied` or `Unavailable`.
- `--policy countdown --n 3` fails only the first three calls, which is what you want when you test retries. Without a policy every call fails.

With `serve` or Docker, send the same options over HTTP:

```sh
curl -X POST http://127.0.0.1:4566/_cloudemu/chaos -d '{"scenario":"outage","native":"s3","duration":"30s"}'
curl -X DELETE http://127.0.0.1:4566/_cloudemu/chaos
```

## Test an alarm

This alarm goes off when a queue gets too long:

```sh
aws cloudwatch put-metric-alarm --alarm-name queue-too-long \
  --namespace MyApp --metric-name QueueLength --statistic Maximum \
  --period 60 --evaluation-periods 1 \
  --threshold 100 --comparison-operator GreaterThanThreshold

aws cloudwatch put-metric-data --namespace MyApp --metric-name QueueLength --value 250
aws cloudwatch describe-alarms --query 'MetricAlarms[0].StateValue'     # "ALARM"
```

- `--namespace` and `--metric-name` say which number the alarm watches.
- `--threshold` and `--comparison-operator` say when it is too much.
- `--period` is the length of one look in seconds, and `--evaluation-periods` how many of them have to be bad.

Add `--alarm-actions <topic ARN>` and the alarm sends a message to that SNS topic.

Virtual machines publish metrics by themselves: 25 percent CPU while they run and 0 when they're stopped. Azure Monitor and Cloud Monitoring work the same way.

## Test your IAM policies

Normally CloudEmu lets everybody in. With `--enforce-auth` it checks the signature of every call, and on AWS your policies decide:

```sh
cloudemu serve --enforce-auth --admin-token devtoken
```

```
   call with Bob's key
          |
          v
   Is the signature right?  -- no -->  403
          |
         yes
          v
   Do Bob's policies allow it?  -- no -->  AccessDenied
          |
         yes
          v
       S3 answers
```

To create the first user you need the admin token, because nobody has a key yet:

```sh
curl -X POST http://localhost:4566/_cloudemu/seed -H "Authorization: Bearer devtoken" \
  -d '{"iamUsers":[{"name":"admin","accessKeys":[{"accessKeyId":"AKIAADMIN00000000001","secretAccessKey":"adminsecret"}]}]}'
```

From here on it's the normal AWS CLI. The admin creates Bob, who may only list buckets:

```sh
export AWS_ENDPOINT_URL=http://localhost:4566 AWS_DEFAULT_REGION=us-east-1
export AWS_ACCESS_KEY_ID=AKIAADMIN00000000001 AWS_SECRET_ACCESS_KEY=adminsecret

aws s3 mb s3://photos
aws iam create-user --user-name bob
aws iam create-access-key --user-name bob
aws iam put-user-policy --user-name bob --policy-name list-buckets --policy-document \
  '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:ListAllMyBuckets","Resource":"*"}]}'
```

Now take Bob's key. `aws s3 ls` works, and `aws s3 ls s3://photos` answers `AccessDenied` and names the permission that is missing.

Good to know:

- **A user without any policy may do everything here.** That's why the admin needs none. The real AWS would refuse everything.
- S3 bucket policies aren't checked.
- S3, Lambda, Route 53, CloudFront and EKS check the resource in a policy. Most others check only the operation. For services such as EFS you need a grant for the whole service, like `elasticfilesystem:*`.
- EKS node group, Fargate profile and add-on ARNs have no id at the end here, unlike on AWS: write `nodegroup/my-cluster/*`, not `nodegroup/my-cluster/my-group/*`. `iam:PassRole` is not checked.
- Azure, Google Cloud, OCI and Kubernetes check who you are, but not what you may do.
- It's made for tests. Don't use it to protect a server that others can reach.

### Keys for the other clouds

**Azure**: `az login` and Terraform get their tokens from CloudEmu. You have nothing to do.

**Google Cloud**: create a service account and a key, with the admin token as bearer token. The key file already points at CloudEmu, so SDKs and `gcloud` can use it:

```sh
P=http://localhost:4569/v1/projects/cloudemu-local/serviceAccounts
curl -X POST $P -H "Authorization: Bearer devtoken" -H "Content-Type: application/json" -d '{"accountId":"my-app"}'
curl -X POST $P/my-app@cloudemu-local.iam.gserviceaccount.com/keys \
  -H "Authorization: Bearer devtoken" | jq -r .privateKeyData | base64 -d > key.json

export GOOGLE_APPLICATION_CREDENTIALS=$PWD/key.json
```

**OCI**: create the user and its key when the server starts, with a [test data](server.md#load-test-data) file on the OCI port. You choose the user OCID, so you can write your OCI config file first:

```json
{ "ociUsers": [{ "id": "ocid1.user.oc1..aaaaaaaaexample", "name": "admin",
    "apiKeys": ["-----BEGIN PUBLIC KEY-----\n...\n-----END PUBLIC KEY-----"] }] }
```

## Can A reach B?

Will the web server reach the database? Ask before you deploy:

```console
$ cloudemu net can-connect i-web i-db --port 5432
NO: no ingress rule allows tcp:5432 from 10.0.1.4
```

```
   i-web  --->  rules going out  --->  same or peered network?  --->  rules coming in  --->  i-db
```

- The first two values are the IDs of the machines. Both have to be running.
- `--port` is the port on the second machine.
- `--protocol` is `tcp` if you don't say. It can also be `udp`, `icmp` or `-1` for all.

CloudEmu sends no packets. It reads the networks and rules you have and works out the answer, for AWS, Azure, Google Cloud and OCI.

`cloudemu net trace i-web 8.8.8.8` shows where the route table sends the traffic: to an internet gateway, a NAT gateway, a peering, or nowhere.

## What would this cost?

```console
$ cloudemu cost
PROVIDER/SERVICE         EST. MONTHLY
aws/compute                        $9.11
TOTAL                              $9.11
```

This is what your machines, databases, disks, clusters and stored files would cost in a month if they ran all the time. Requests and data transfer aren't in it. It's good for noticing that your Terraform starts six NAT gateways. It doesn't replace the real bill.

`--json` prints every resource with its price.

## Move the clock

Nobody wants to wait five minutes in a test. In Go you can bring your own clock:

```go
clock := config.NewFakeClock(time.Now())
aws := cloudemu.NewAWS(config.WithClock(clock))

clock.Advance(6 * time.Minute)
```

Everything that depends on time follows it: alarms, expiry dates, and the five minutes in which a FIFO queue drops duplicates.

## Record and replay

CloudEmu can write down every answer and play it back later:

```sh
cloudemu serve --vcr record --vcr-cassette ./session.json    # use it, then stop it
cloudemu serve --vcr replay --vcr-cassette ./session.json    # same answers again
```

- `--vcr` is `record` or `replay`.
- `--vcr-cassette` is the file with the recording. It's written when you stop the server.

When you replay, a request that isn't in the recording gets a 501.
