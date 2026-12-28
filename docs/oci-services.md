# OCI services

CloudEmu has 10 OCI services (Oracle Cloud Infrastructure). Your OCI SDK, the `oci` CLI and Terraform can use them. OCI is off by default, so name it when you start the server:

```bash
cloudemu serve --providers aws,azure,gcp,oci      # OCI listens on port 4571
```

Any HTTP client will do for a first look:

```bash
OCI=http://localhost:4571
TENANCY=ocid1.tenancy.oc1..aaaaaaaacloudemulocaltenancy
NS=$(curl -s $OCI/n | tr -d '"')

curl -X POST $OCI/n/$NS/b -H "Content-Type: application/json" \
  -d "{\"name\":\"photos\",\"compartmentId\":\"$TENANCY\"}"
curl -X PUT $OCI/n/$NS/b/photos/o/cat.txt --data-binary meow
curl $OCI/n/$NS/b/photos/o/cat.txt
# meow
```

The tenancy is also the root compartment. Requests don't need a signature unless you turn on [`--enforce-auth`](auth.md#oci-add-an-api-key).

## The same everywhere

- Lists need a `compartmentId`, as in OCI. Only things that live inside something else, such as the objects of a bucket, don't.
- Creating something in a compartment that doesn't exist is a `404 NotAuthorizedOrNotFound`.
- Where OCI works in the background, the answer carries a work request that you can poll. The work itself is already done, so you won't see a table in `CREATING`.
- If you ask for something that isn't there, you get a `501` that says what is missing.
- Use `freeformTags`. `definedTags` are kept only on buckets, compartments, VCNs, topics and subscriptions. The other services refuse them or leave them out of the answer.

## What each service has

- **Object Storage**: buckets, objects and their versions, rename, copy, storage tiers, multipart uploads, pre-authenticated requests, retention and lifecycle rules.
- **Compute**: instances and their power actions, shapes, images, VNIC attachments, instance configurations and pools.
- **Block Volume**: volumes, boot volumes, attachments, backups and volume groups.
- **Networking (VCN)**: VCNs, subnets, security lists, network security groups, route tables, DHCP options, VNICs, private and public IPs, local peering, and internet, NAT and service gateways.
- **Identity**: compartments, users, groups, memberships, API keys and policies.
- **Vault**: vaults, keys, secrets and the versions of both. You can encrypt, decrypt, sign and verify.
- **NoSQL Database**: tables, indexes, rows and simple queries.
- **Monitoring**: metrics, alarms and their history.
- **Logging**: log groups and logs, ingestion and search.
- **Notifications**: topics, subscriptions and messages.
- **Work requests**: the status, errors and logs of a request.

The rest of this page has the details and limits of each.

## Object Storage

Missing: replication, private endpoints, re-encryption, batch delete, `restoreObjects` (you can read an archived object directly), `makeBucketWritable` and changes to the namespace metadata. The S3 compatibility API isn't there either.

A copy works only within the same region and namespace. A pre-authenticated request for a whole bucket treats `objectName` as a prefix, and you can list with it if you set `bucketListingAction` to `ListObjects`.

A bucket with objects or open uploads can't be deleted. A retention rule that is locked can't be made weaker.

## Compute and Block Volume

To launch an instance you need a shape from `ListShapes`, an image or a boot volume, an availability domain and a subnet. A flexible shape takes `shapeConfig` within its limits.

An instance reports the CPU, network and disk metrics of `oci_computeagent` to Monitoring.

You can attach a volume only in its own availability domain, and to several instances only if each attachment is `isShareable`. A boot volume can be moved only while its instance is stopped. Volumes have 50 to 32,768 GB, and `vpusPerGB` is 0, 10, 20 or a step of ten from 30 to 120.

Missing: backup policies, capacity reservations, dedicated hosts, console connections and the Autoscaling API.

## Networking

There are no dynamic routing gateways and no remote peering. Connect two VCNs with local peering gateways.

## Identity

Policies are kept as you write them. CloudEmu can't judge one with a `where` condition or an unusual resource family, and no request is ever refused because of a policy.

Moving a compartment and the Quotas API are missing.

## Vault

Encryption is real. AES and RSA keys encrypt, RSA and ECDSA keys sign, and an old ciphertext still decrypts after you rotate the key. The format is CloudEmu's own, though, so the real OCI can't read it. The keys are in your snapshots, so treat a snapshot like a secret.

Nothing is deleted at once. A deletion is scheduled, the resource stays in `PENDING_DELETION`, and nothing removes it later. Until you cancel, its name stays taken.

`exportKey`, automatic key rotation, external keys and `desiredState` are missing.

### More than one vault

A real vault has an address of its own. Here all vaults share the server's address, so with two vaults CloudEmu can't know which one a `CreateKey` or `ListKeys` is meant for. It answers 400.

Give each vault its own host name to fix that:

```bash
cloudemu serve --providers aws,azure,gcp,oci --oci-kms-endpoint-domain kms.localhost
```

The vault then reports addresses like `http://<label>-management.kms.localhost:4571`. These names have to lead to your machine. Many systems don't resolve `*.localhost`, so add a line per vault to `/etc/hosts`, or use a domain that your DNS knows.

If you write the HTTP requests yourself, `?vaultId=` works too.

## NoSQL Database

You create and change a table with a DDL statement, and CloudEmu really parses it. It knows the simple types and `JSON`, `NOT NULL`, `DEFAULT`, `PRIMARY KEY` with `SHARD`, a TTL in days, and adding or dropping a column.

It refuses primary keys of more than two columns, `ARRAY`, `MAP`, `RECORD` and `ENUM`, generated and `UUID` columns, a TTL in hours, `MODIFY` and indexes on a JSON path.

A query is `SELECT *` or `DELETE FROM` on one table, with `=` conditions joined by `AND`. Anything else is an error. Prepared statements and usage numbers are missing.

## Monitoring

An alarm query looks like this:

```text
CpuUtilization[1m]{resourceId = "ocid1.instance..."}.mean() > 80
```

One metric, one threshold, and dimensions with `=` or `!=`. `=~` and `!~` are errors. A more complex query is stored, but the alarm never fires.

Without a `pendingDuration` an alarm fires on the first bad value. In OCI the default is one minute. `suppression` and `overrides` are refused.

## Logging

A search looks like this:

```text
search "<compartment>/<log group>/<log>" | where <field> = '<value>' and ... | sort by datetime desc
```

You can leave out parts of the target or use `*`. `or`, `not`, comparisons, `summarize` and the other operators are errors, so you never get an empty result by mistake.

Only a `CUSTOM` log takes entries from you. Retention is 30 to 180 days in steps of 30. A log group must be empty before you delete it. Agent configurations and saved searches are missing.

## Notifications

A subscription starts as `PENDING` and must be confirmed. The real service mails a token for that. Here you find the token in the answer to `CreateSubscription`:

```bash
curl "$OCI/20181201/subscriptions/<id>/confirmation?token=<token>&protocol=CUSTOM_HTTPS"
```

Nothing is really sent, neither mail nor HTTP. From Go you can read the last 100 messages of a subscription with `Deliveries`.

Topic names are unique in the whole tenancy.
