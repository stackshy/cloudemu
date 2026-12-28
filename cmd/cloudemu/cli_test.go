//go:build unix

package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestCLI holds the real CLI rows: aws, kubectl, az and gcloud used as a
// user uses them against serve. Each runs in a private environment built by
// servetest.CLIEnv, so no real credentials or cloud can be reached.
func TestCLI(t *testing.T) {
	runServeRows(t, []serveRow{
		{Name: "CL1", Leg: servetest.LegAWS, Run: cliAWS},
		{Name: "CL1/ec2-missing-vpc", Leg: servetest.LegAWS, Run: cliAWSError("InvalidVpcID.NotFound", "ec2", "describe-vpcs", "--vpc-ids", "vpc-nope")},
		{Name: "CL1/iam-missing-user", Leg: servetest.LegAWS, Run: cliAWSError("NoSuchEntity", "iam", "get-user", "--user-name", "nope")},
		{Name: "CL1/sqs-throttled", Leg: servetest.LegAWS, Run: cliSQSThrottled},
		{Name: "CL1/s3-head-missing", Leg: servetest.LegAWS, Run: cliS3HeadMissing},
		{Name: "CL1/lambda-missing-function", Leg: servetest.LegAWS,
			Run: cliAWSError("ResourceNotFoundException", "lambda", "get-function", "--function-name", "nope")},
		{Name: "CL1/cloudtrail-lookup-failed", Leg: servetest.LegAWS, Run: cliCloudTrailFailed},
		{Name: "CL2", Leg: servetest.LegOther, Opts: []servetest.Option{servetest.WithProviders(servetest.AWS, servetest.K8s)}, Run: cliKubectl},
		{Name: "CL2/get-missing-configmap", Leg: servetest.LegOther, Opts: []servetest.Option{servetest.WithProviders(servetest.AWS, servetest.K8s)},
			Run: cliKubectlMissingConfigMap},
		{Name: "CL4", Leg: servetest.LegAzure, Run: cliAz},
		{Name: "CL4/subnet-delete-in-use", Leg: servetest.LegAzure, Run: cliAzSubnetInUse},
		{Name: "CL4/vnet-show-unavailable", Leg: servetest.LegAzure, Run: cliAzVNetUnavailable},
		{Name: "CL4/keyvault-secret-missing", Leg: servetest.LegAzure, Run: cliAzKeyVaultSecretMissing},
		{Name: "CL4/activity-log-failed", Leg: servetest.LegAzure, Run: cliAzActivityFailed},
		{Name: "CL4/storage-container-account-key", Leg: servetest.LegAzure, Run: cliAzContainerAccountKey,
			Opts: []servetest.Option{servetest.WithEnforceAuth("")},
			Gap:  &servetest.Gap{Issues: []string{"D2"}, Symptom: `Authentication failure`}},
		{Name: "CL5", Leg: servetest.LegGCP, Run: cliGcloud},
		{Name: "CL5/storage-ls-missing", Leg: servetest.LegGCP, Run: cliGcloudMissingBucket},
		{Name: "CL5/disk-delete-attached", Leg: servetest.LegGCP, Run: cliGcloudDeleteAttachedDisk},
		{Name: "CL5/topic-unknown-project", Leg: servetest.LegGCP, Run: cliGcloudTopicUnknownProject},
	})
}

// cliRestartRow is one TestCLIRestart row: real CLI calls, a --persist
// restart, then real CLI calls again. Each call starts with the name of its
// tool, one of tools; the argument cliOutput stands for what the call before
// it printed. want is a regexp the output of the last after call must match.
//
// cliBeforeOutput in an after call stands for what the last before call
// printed, such as a generated name.
type cliRestartRow struct {
	name   string
	leg    servetest.Leg
	tools  []string
	before [][]string
	after  [][]string
	want   string
	gap    *servetest.Gap

	// enforceAuth starts serve with --enforce-auth; the aws CLI then signs
	// with seededAWSKey, and gcloud sends an access token of a service account.
	enforceAuth bool
	// handOver may change the tools for the after calls, given the output of
	// the last before call.
	handOver func(out string, tools map[string]cli) error
}

// cliBeforeOutput in an after call stands for what the last before call
// printed, such as the id of an upload.
const cliBeforeOutput = "{before}"

// TestCLIRestart holds the rows that use a real CLI, restart serve with
// --persist, and use the CLI again. Each row runs on its own instance.
func TestCLIRestart(t *testing.T) {
	runCLIRestartRows(t, []cliRestartRow{
		{
			name: "CLP1", leg: servetest.LegAWS, tools: []string{"aws"},
			before: [][]string{{"aws", "s3", "mb", "s3://clp1-bucket"}},
			after:  [][]string{{"aws", "s3", "ls"}},
			want:   `clp1-bucket`,
		},
		{
			name: "CLP2", leg: servetest.LegAzure, tools: []string{"az"},
			before: [][]string{{"az", "group", "create", "-n", "clp2-rg", "-l", "eastus"}},
			after:  [][]string{{"az", "group", "show", "-n", "clp2-rg", "--query", "name", "-o", "tsv"}},
			want:   `(?m)^clp2-rg$`,
		},
		{
			name: "aws-reserved-instance", leg: servetest.LegAWS, tools: []string{"aws"},
			before: [][]string{{
				"aws", "ec2", "purchase-reserved-instances-offering",
				"--reserved-instances-offering-id", "649fd0c8-1yr-std-noupfront", "--instance-count", "2",
			}},
			after: [][]string{{
				"aws", "ec2", "describe-reserved-instances",
				"--query", "ReservedInstances[].[InstanceType,State,InstanceCount]", "--output", "text",
			}},
			want: `(?m)^t3\.medium\s+active\s+2$`,
		},
		{
			name: "aws-savings-plan", leg: servetest.LegAWS, tools: []string{"aws"},
			before: [][]string{
				{
					"aws", "savingsplans", "create-savings-plan",
					"--savings-plan-offering-id", "sp-offering-compute-1yr-no", "--commitment", "1.25",
				},
				cliSavingsPlansInOtherRegion(),
			},
			after: [][]string{cliSavingsPlansInOtherRegion()},
			want:  `(?m)^Compute\s+active\s+1\.25$`,
		},
		{
			name: "aws-quota-request", leg: servetest.LegAWS, tools: []string{"aws"},
			before: [][]string{{
				"aws", "service-quotas", "request-service-quota-increase",
				"--service-code", "lambda", "--quota-code", "L-B99A9384", "--desired-value", "2500",
			}},
			after: [][]string{{"aws", "service-quotas", "list-requested-service-quota-change-history", "--service-code", "lambda"}},
			want:  `"DesiredValue": 2500\b`,
		},
		{
			name: "az-activity-log", leg: servetest.LegAzure, tools: []string{"az"},
			before: [][]string{
				{"az", "group", "create", "-n", "cli-activity-rg", "-l", "eastus"},
				{"az", "network", "vnet", "create", "-g", "cli-activity-rg", "-n", "cli-activity-vnet"},
			},
			after: [][]string{{
				"az", "monitor", "activity-log", "list", "-g", "cli-activity-rg", "--offset", "1h",
				"--query", "[?ends_with(resourceId, 'cli-activity-vnet')].operationName.value", "-o", "tsv",
			}},
			want: `(?m)^Microsoft\.Network/virtualNetworks/write$`,
		},
		{
			// The az kusto commands are an extension, so the row uses the ARM
			// resource commands of az itself.
			name: "az-kusto-cluster", leg: servetest.LegAzure, tools: []string{"az"},
			before: [][]string{
				{"az", "group", "create", "-n", "cli-kusto-rg", "-l", "eastus"},
				{
					"az", "resource", "create", "--id", cliKustoCluster, "--api-version", "2023-08-15", "--is-full-object",
					"--properties", `{"location":"eastus","sku":{"name":"Standard_D11_v2","tier":"Standard","capacity":2}}`,
				},
			},
			after: [][]string{{
				"az", "resource", "show", "--ids", cliKustoCluster, "--api-version", "2023-08-15",
				"--query", "properties.uri", "-o", "tsv",
			}},
			want: `(?m)^https://clikusto\.eastus\.kusto\.windows\.net$`,
		},
		{
			name: "az-cosmos-container", leg: servetest.LegAzure, tools: []string{"az"},
			before: [][]string{
				{"az", "group", "create", "-n", "cli-cosmos-rg", "-l", "eastus"},
				{"az", "cosmosdb", "create", "-g", "cli-cosmos-rg", "-n", "clicosmos"},
				{"az", "cosmosdb", "sql", "database", "create", "-g", "cli-cosmos-rg", "-a", "clicosmos", "-n", "cli-db"},
				{
					"az", "cosmosdb", "sql", "container", "create", "-g", "cli-cosmos-rg", "-a", "clicosmos", "-d", "cli-db",
					"-n", "cli-items", "-p", "/pk", "--ttl", "3600",
				},
			},
			after: [][]string{{
				"az", "cosmosdb", "sql", "container", "show", "-g", "cli-cosmos-rg", "-a", "clicosmos", "-d", "cli-db", "-n", "cli-items",
				"--query", "[name, resource.partitionKey.paths[0], to_string(resource.defaultTtl)]", "-o", "tsv",
			}},
			want: `(?m)^cli-items\s+/pk\s+3600$`,
		},
		{
			name: "az-disk-wait", leg: servetest.LegAzure, tools: []string{"az"},
			before: [][]string{
				{"az", "group", "create", "-n", "cli-disk-rg", "-l", "eastus"},
				{"az", "disk", "create", "-g", "cli-disk-rg", "-n", "cli-disk", "--size-gb", "8", "--no-wait"},
			},
			after: [][]string{
				{"az", "disk", "wait", "-g", "cli-disk-rg", "-n", "cli-disk", "--created"},
				{"az", "disk", "show", "-g", "cli-disk-rg", "-n", "cli-disk", "--query", "provisioningState", "-o", "tsv"},
			},
			want: `(?m)^Succeeded$`,
		},
		{
			name: "aws-transact-token", leg: servetest.LegAWS, tools: []string{"aws"},
			before: [][]string{
				{
					"aws", "dynamodb", "create-table", "--table-name", "cli-transact", "--billing-mode", "PAY_PER_REQUEST",
					"--attribute-definitions", "AttributeName=pk,AttributeType=S", "--key-schema", "AttributeName=pk,KeyType=HASH",
				},
				cliTransactAddOne(),
			},
			after: [][]string{
				cliTransactAddOne(),
				{
					"aws", "dynamodb", "get-item", "--table-name", "cli-transact", "--key", `{"pk":{"S":"counter"}}`,
					"--query", "Item.hits.N", "--output", "text",
				},
			},
			want: `(?m)^1$`,
		},
		{
			name: "aws-assume-role", leg: servetest.LegAWS, tools: []string{"aws"}, enforceAuth: true,
			before: [][]string{
				{"aws", "iam", "create-role", "--role-name", stsRowRole, "--assume-role-policy-document", stsRowTrust},
				{
					"aws", "sts", "assume-role", "--role-arn", stsRowRoleARN, "--role-session-name", "cli",
					"--query", "Credentials", "--output", "json",
				},
			},
			handOver: cliUseSession,
			after:    [][]string{{"aws", "sts", "get-caller-identity", "--query", "Arn", "--output", "text"}},
			want:     `(?m)^arn:aws:sts::000000000000:assumed-role/rt-sts-role/cli$`,
		},
		{
			name: "az-table-entity", leg: servetest.LegAzure, tools: []string{"az"},
			before: [][]string{
				{"az", "group", "create", "-n", "cli-table-rg", "-l", "eastus"},
				{"az", "storage", "account", "create", "-n", "clitableacct", "-g", "cli-table-rg", "-l", "eastus", "--sku", "Standard_LRS"},
				cliAzTable("table", "create", "-n", "clitable"),
				cliAzTable("entity", "insert", "-t", "clitable", "-e", "PartitionKey=org", "RowKey=alice", "color=blue"),
			},
			after: [][]string{cliAzTable("entity", "show", "-t", "clitable", "--partition-key", "org", "--row-key", "alice",
				"--query", "color", "-o", "tsv")},
			want: `(?m)^blue$`,
		},
		cliLayerRow(t),
		cliLayerDownloadRow(t),
		{
			// gcloud has no endpoint override for budgets, so the row uses a
			// project link; TestServeStateRoundTrip covers the budget.
			name: "gcloud-billing-project", leg: servetest.LegGCP, tools: []string{"gcloud"},
			before: [][]string{
				{"gcloud", "projects", "create", "cli-billing", "--no-enable-cloud-apis"},
				{"gcloud", "billing", "projects", "link", "cli-billing", "--billing-account=012345-567890-ABCDEF"},
			},
			after: [][]string{{
				"gcloud", "billing", "projects", "describe", "cli-billing", "--format=value(billingAccountName,billingEnabled)",
			}},
			want: `(?m)^billingAccounts/012345-567890-ABCDEF\s+True$`,
		},
		{
			// The message acknowledged before the restart is not delivered again.
			name: "gcloud-pubsub-pull", leg: servetest.LegGCP, tools: []string{"gcloud"},
			before: [][]string{
				{"gcloud", "pubsub", "topics", "create", "cli-pull-topic"},
				{"gcloud", "pubsub", "subscriptions", "create", "cli-pull-sub", "--topic=cli-pull-topic"},
				{"gcloud", "pubsub", "topics", "publish", "cli-pull-topic", "--message=before"},
				cliPubSubPull("cli-pull-sub"),
				{"gcloud", "pubsub", "topics", "publish", "cli-pull-topic", "--message=kept"},
			},
			after: [][]string{cliPubSubPull("cli-pull-sub")},
			want:  `^kept\s*$`,
		},
		{
			// The seek brings back the message acknowledged after the snapshot.
			name: "gcloud-pubsub-seek", leg: servetest.LegGCP, tools: []string{"gcloud"},
			before: [][]string{
				{"gcloud", "pubsub", "topics", "create", "cli-seek-topic"},
				{"gcloud", "pubsub", "subscriptions", "create", "cli-seek-sub", "--topic=cli-seek-topic"},
				{"gcloud", "pubsub", "topics", "publish", "cli-seek-topic", "--message=replayed"},
				{"gcloud", "pubsub", "snapshots", "create", "cli-seek-snapshot", "--subscription=cli-seek-sub"},
				cliPubSubPull("cli-seek-sub"),
			},
			after: [][]string{
				{"gcloud", "pubsub", "subscriptions", "seek", "cli-seek-sub", "--snapshot=cli-seek-snapshot"},
				cliPubSubPull("cli-seek-sub"),
			},
			want: `^replayed\s*$`,
		},
		{
			name: "aws-re2-default-view", leg: servetest.LegAWS, tools: []string{"aws"},
			before: [][]string{
				{
					"aws", "resource-explorer-2", "create-view", "--view-name", "cli-default",
					"--query", "View.ViewArn", "--output", "text",
				},
				{"aws", "resource-explorer-2", "associate-default-view", "--view-arn", cliOutput},
			},
			after: [][]string{{"aws", "resource-explorer-2", "get-default-view", "--query", "ViewArn", "--output", "text"}},
			want:  `(?m)^arn:aws:resource-explorer-2:[^:]+:[0-9]{12}:view/cli-default/`,
		},
		cliMultipartRow(t),
		{
			name: "gcloud-access-token", leg: servetest.LegGCP, tools: []string{"gcloud"}, enforceAuth: true,
			before: [][]string{{"gcloud", "storage", "buckets", "create", "gs://cli-token-bucket"}},
			after:  [][]string{{"gcloud", "storage", "ls"}},
			want:   `(?m)^gs://cli-token-bucket/$`,
		},
		{
			name: "gcloud-vpc-peerings", leg: servetest.LegGCP, tools: []string{"gcloud"},
			before: [][]string{{
				"gcloud", "services", "vpc-peerings", "connect", "--network=cli-peering", "--ranges=cli-range-a,cli-range-b",
			}},
			after: [][]string{{
				"gcloud", "services", "vpc-peerings", "list", "--network=cli-peering",
				"--format=value(peering,reservedPeeringRanges.list())",
			}},
			want: `(?m)^servicenetworking-googleapis-com\s+cli-range-a,cli-range-b$`,
		},
		{
			name: "gcloud-asset-feed", leg: servetest.LegGCP, tools: []string{"gcloud"},
			before: [][]string{{
				"gcloud", "asset", "feeds", "create", "cli-feed", "--project=cloudemu-local", "--content-type=resource",
				"--asset-types=storage.googleapis.com/Bucket", "--pubsub-topic=projects/cloudemu-local/topics/cli-feed-topic",
			}},
			after: [][]string{{
				"gcloud", "asset", "feeds", "describe", "cli-feed", "--project=cloudemu-local",
				"--format=value(contentType,feedOutputConfig.pubsubDestination.topic)",
			}},
			want: `(?m)^RESOURCE\s+projects/cloudemu-local/topics/cli-feed-topic$`,
		},
		{
			name: "gcloud-sql-operations", leg: servetest.LegGCP, tools: []string{"gcloud"},
			before: [][]string{{
				"gcloud", "sql", "instances", "create", "cli-sql-ops", "--database-version=POSTGRES_15",
				"--tier=db-f1-micro", "--region=us-central1", "--async",
			}},
			after: [][]string{{
				"gcloud", "sql", "operations", "list", "--instance=cli-sql-ops", "--format=value(operationType,status)",
			}},
			want: `(?m)^CREATE\s+DONE$`,
		},
		{
			name: "gcloud-compute-operation", leg: servetest.LegGCP, tools: []string{"gcloud"},
			before: [][]string{
				{"gcloud", "compute", "disks", "create", "cli-op-disk", "--zone=us-central1-a", "--size=10GB"},
				{"gcloud", "compute", "operations", "list", "--format=value(name)"},
			},
			after: [][]string{{
				"gcloud", "compute", "operations", "describe", cliBeforeOutput, "--zone=us-central1-a",
				"--format=value(operationType,status,targetLink.basename())",
			}},
			want: `(?m)^insert\s+DONE\s+cli-op-disk$`,
		},
		{
			name: "gcloud-redis-operation", leg: servetest.LegGCP, tools: []string{"gcloud"},
			before: [][]string{{
				"gcloud", "redis", "instances", "create", "cli-redis", "--region=us-central1", "--size=1", "--async",
				"--format=value(name)",
			}},
			after: [][]string{{
				"gcloud", "redis", "operations", "describe", cliBeforeOutput, "--region=us-central1",
				"--format=value(done,metadata.verb,response.name)",
			}},
			want: `(?m)^True\s+create\s+projects/` + defaultProject + `/locations/us-central1/instances/cli-redis$`,
		},
		{
			name: "gcloud-filestore", leg: servetest.LegGCP, tools: []string{"gcloud"},
			before: [][]string{{
				"gcloud", "filestore", "instances", "create", "cli-nfs", "--async", "--zone", "us-central1-a", "--tier", "BASIC_HDD",
				"--file-share", "name=share1,capacity=1TB", "--network", "name=default",
			}},
			after: [][]string{{
				"gcloud", "filestore", "instances", "describe", "cli-nfs", "--zone", "us-central1-a", "--format", "value(name,tier,state)",
			}},
			want: `/locations/us-central1-a/instances/cli-nfs\s+BASIC_HDD\s+READY`,
		},
		{
			name: "az-eventhubs-namespace", leg: servetest.LegAzure, tools: []string{"az"},
			before: [][]string{
				{"az", "group", "create", "-n", "cli-eh-rg", "-l", "eastus"},
				{"az", "eventhubs", "namespace", "create", "-g", "cli-eh-rg", "-n", "cli-eh-ns", "-l", "eastus", "--sku", "Standard", "--capacity", "2"},
			},
			after: [][]string{{
				"az", "eventhubs", "namespace", "show", "-g", "cli-eh-rg", "-n", "cli-eh-ns",
				"--query", "[name,sku.name,to_string(sku.capacity),provisioningState]", "-o", "tsv",
			}},
			want: `^cli-eh-ns\s+Standard\s+2\s+Succeeded\s*$`,
		},
		{
			name: "az-synapse-workspace", leg: servetest.LegAzure, tools: []string{"az"},
			before: [][]string{
				{"az", "group", "create", "-n", "cli-syn-rg", "-l", "eastus"},
				{"az", "storage", "account", "create", "-g", "cli-syn-rg", "-n", "clisynstore", "-l", "eastus", "--hns", "true"},
				{
					"az", "synapse", "workspace", "create", "-g", "cli-syn-rg", "-n", "cli-syn-ws", "-l", "eastus",
					"--storage-account", "clisynstore", "--file-system", "data",
					"--sql-admin-login-user", "sqladmin", "--sql-admin-login-password", "Not-a-real-1",
				},
			},
			after: [][]string{{
				"az", "synapse", "workspace", "show", "-g", "cli-syn-rg", "-n", "cli-syn-ws",
				"--query", "[name,sqlAdministratorLogin,defaultDataLakeStorage.filesystem,provisioningState]", "-o", "tsv",
			}},
			want: `^cli-syn-ws\s+sqladmin\s+data\s+Succeeded\s*$`,
		},
		{
			name: "az-servicebus-namespace", leg: servetest.LegAzure, tools: []string{"az"},
			before: [][]string{
				{"az", "group", "create", "-n", "cli-sb-rg", "-l", "eastus"},
				{"az", "servicebus", "namespace", "create", "-g", "cli-sb-rg", "-n", "cli-sb-ns", "-l", "eastus", "--sku", "Standard"},
			},
			after: [][]string{{
				"az", "servicebus", "namespace", "show", "-g", "cli-sb-rg", "-n", "cli-sb-ns",
				"--query", "[name,sku.name,provisioningState]", "-o", "tsv",
			}},
			want: `^cli-sb-ns\s+Standard\s+Succeeded\s*$`,
		},
		{
			// Cloud Build is not served, so a new project has it disabled.
			name: "gcloud-services", leg: servetest.LegGCP, tools: []string{"gcloud"},
			before: [][]string{
				{"gcloud", "services", "enable", "cloudbuild.googleapis.com", "sheets.googleapis.com"},
				{"gcloud", "services", "disable", "sheets.googleapis.com"},
			},
			after: [][]string{{
				"gcloud", "services", "list", "--enabled", "--filter=config.name:(cloudbuild sheets container)", "--format=value(config.name,state)",
			}},
			want: `^cloudbuild\.googleapis\.com\s+ENABLED\ncontainer\.googleapis\.com\s+ENABLED\s*$`,
		},
		{
			// gcloud asks Service Usage whether the API is enabled first.
			name: "gcloud-gke-cluster", leg: servetest.LegGCP, tools: []string{"gcloud"},
			before: [][]string{{"gcloud", "container", "clusters", "create", "cli-gke", "--zone=us-central1-a", "--num-nodes=1"}},
			after: [][]string{{
				"gcloud", "container", "clusters", "describe", "cli-gke", "--zone=us-central1-a", "--format=value(name,status,currentNodeCount)",
			}},
			want: `(?m)^cli-gke\s+RUNNING\s+1$`,
		},
		{
			name: "gcloud-run-deploy", leg: servetest.LegGCP, tools: []string{"gcloud"},
			before: [][]string{{
				"gcloud", "run", "deploy", "cli-run", "--image=us-docker.pkg.dev/cloudrun/container/hello", "--region=us-central1",
				"--no-allow-unauthenticated",
			}},
			after: [][]string{{
				"gcloud", "run", "services", "describe", "cli-run", "--region=us-central1",
				"--format=value(metadata.name,status.conditions[0].status)",
			}},
			want: `(?m)^cli-run\s+True$`,
		},
		cliFunctionsDeployRow(t),
		cliWhatIfRow(t),
	})
}

// cliSavingsPlansInOtherRegion lists the plans through a region other than
// the one they were bought in: Savings Plans belong to the account.
func cliSavingsPlansInOtherRegion() []string {
	return []string{
		"aws", "savingsplans", "describe-savings-plans", "--region", "eu-west-1",
		"--query", "savingsPlans[].[savingsPlanType,state,commitment]", "--output", "text",
	}
}

// cliUseSession makes the aws CLI sign with the credentials assume-role
// printed.
func cliUseSession(out string, tools map[string]cli) error {
	var creds struct{ AccessKeyId, SecretAccessKey, SessionToken string }
	if err := json.Unmarshal([]byte(out), &creds); err != nil {
		return fmt.Errorf("assume-role printed %q: %w", out, err)
	}

	tools["aws"] = tools["aws"].withEnv("AWS_ACCESS_KEY_ID="+creds.AccessKeyId,
		"AWS_SECRET_ACCESS_KEY="+creds.SecretAccessKey, "AWS_SESSION_TOKEN="+creds.SessionToken)

	return nil
}

// cliAzTable is an az storage call on the table service of account
// clitableacct. The key is not checked without --enforce-auth.
func cliAzTable(args ...string) []string {
	return slices.Concat([]string{"az", "storage"}, args, []string{"--account-name", "clitableacct", "--account-key", "a2V5"})
}

// cliLayerRow publishes a layer, restarts, then creates and invokes a function
// that imports it. The function reports the hash of its own zip, without the
// layer, and the layer's real size.
func cliLayerRow(t *testing.T) cliRestartRow {
	t.Helper()

	dir := t.TempDir()
	zips := map[string][]byte{}

	for file, src := range map[string]string{
		"layer.zip": "python/helper.py", "function.zip": "index.py",
	} {
		b, err := zipOf(src, "def handler(event, context):\n    return event\n")
		if err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(filepath.Join(dir, file), b, 0o600); err != nil {
			t.Fatal(err)
		}

		zips[file] = b
	}

	sum := sha256.Sum256(zips["function.zip"])

	return cliRestartRow{
		name: "aws-lambda-layer", leg: servetest.LegAWS, tools: []string{"aws"},
		before: [][]string{{
			"aws", "lambda", "publish-layer-version", "--layer-name", "cli-layer", "--compatible-runtimes", "python3.12",
			"--zip-file", "fileb://" + filepath.Join(dir, "layer.zip"),
		}},
		after: [][]string{
			{
				"aws", "lambda", "create-function", "--function-name", "cli-layer-fn", "--runtime", "python3.12",
				"--handler", "index.handler", "--role", "arn:aws:iam::000000000000:role/cli-lambda",
				"--layers", "arn:aws:lambda:us-east-1:000000000000:layer:cli-layer:1",
				"--zip-file", "fileb://" + filepath.Join(dir, "function.zip"),
			},
			{"aws", "lambda", "invoke", "--function-name", "cli-layer-fn", filepath.Join(dir, "out.json")},
			{
				"aws", "lambda", "get-function-configuration", "--function-name", "cli-layer-fn",
				"--query", "[CodeSha256, to_string(Layers[0].CodeSize)]", "--output", "text",
			},
		},
		want: "^" + regexp.QuoteMeta(base64.StdEncoding.EncodeToString(sum[:])) + `\s+` + strconv.Itoa(len(zips["layer.zip"])) + `\s*$`,
	}
}

// cliLayerDownloadRow publishes a layer, restarts, downloads the layer with
// curl from the link GetLayerVersion returns, and publishes the download as
// another layer: it has the hash of the first.
func cliLayerDownloadRow(t *testing.T) cliRestartRow {
	t.Helper()

	b, err := layerDownloadZip()
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	layer, download := filepath.Join(dir, "layer.zip"), filepath.Join(dir, "download.zip")

	if err := os.WriteFile(layer, b, 0o600); err != nil {
		t.Fatal(err)
	}

	sum := sha256.Sum256(b)

	return cliRestartRow{
		name: "aws-lambda-layer-download", leg: servetest.LegAWS, tools: []string{"aws", "curl"},
		before: [][]string{{
			"aws", "lambda", "publish-layer-version", "--layer-name", "cli-download", "--zip-file", "fileb://" + layer,
		}},
		after: [][]string{
			{
				"aws", "lambda", "get-layer-version", "--layer-name", "cli-download", "--version-number", "1",
				"--query", "Content.Location", "--output", "text",
			},
			{"curl", "-q", "-fsS", "-o", download, cliOutput},
			{
				"aws", "lambda", "publish-layer-version", "--layer-name", "cli-download-copy", "--zip-file", "fileb://" + download,
				"--query", "Content.CodeSha256", "--output", "text",
			},
		},
		want: "^" + regexp.QuoteMeta(base64.StdEncoding.EncodeToString(sum[:])) + `\s*$`,
	}
}

// cliKustoCluster is the cluster of the az-kusto-cluster row.
const cliKustoCluster = "/subscriptions/" + azureSub + "/resourceGroups/cli-kusto-rg/providers/Microsoft.Kusto/clusters/clikusto"

// cliPubSubPull pulls and acknowledges every message of the row's subscription
// and prints their bodies.
func cliPubSubPull(sub string) []string {
	return []string{
		"gcloud", "pubsub", "subscriptions", "pull", sub, "--auto-ack", "--limit=10",
		"--format=value(message.data.decode(base64))",
	}
}

// cliMultipartRow starts a multipart upload, restarts, then sends the part and
// completes the upload.
func cliMultipartRow(t *testing.T) cliRestartRow {
	t.Helper()

	const body = "one part sent after the restart"

	file := filepath.Join(t.TempDir(), "part.bin")
	if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	obj := []string{"--bucket", "cli-multipart", "--key", "big.bin"}
	s3api := func(op string, args ...string) []string {
		return slices.Concat([]string{"aws", "s3api", op}, obj, args)
	}

	return cliRestartRow{
		name: "aws-s3-multipart", leg: servetest.LegAWS, tools: []string{"aws"},
		before: [][]string{
			{"aws", "s3api", "create-bucket", "--bucket", "cli-multipart"},
			s3api("create-multipart-upload", "--query", "UploadId", "--output", "text"),
		},
		after: [][]string{
			s3api("upload-part", "--upload-id", cliBeforeOutput, "--part-number", "1", "--body", file),
			s3api("complete-multipart-upload", "--upload-id", cliBeforeOutput, "--multipart-upload",
				fmt.Sprintf(`{"Parts":[{"PartNumber":1,"ETag":"%x"}]}`, md5.Sum([]byte(body)))),
			s3api("head-object", "--query", "ContentLength", "--output", "text"),
		},
		want: `(?m)^` + strconv.Itoa(len(body)) + `$`,
	}
}

// cliFunctionsDeployRow deploys a function from a local folder: gcloud asks for
// an upload URL, uploads the zipped folder and waits for the operation.
func cliFunctionsDeployRow(t *testing.T) cliRestartRow {
	t.Helper()

	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "main.py"), []byte("def hello(request):\n    return 'hello'\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	return cliRestartRow{
		name: "gcloud-functions-deploy", leg: servetest.LegGCP, tools: []string{"gcloud"},
		before: [][]string{{"gcloud", "services", "enable", "cloudbuild.googleapis.com"}, {
			"gcloud", "functions", "deploy", "cli-hello", "--no-gen2", "--region", "us-central1", "--runtime", "python312",
			"--entry-point", "hello", "--trigger-http", "--no-allow-unauthenticated", "--memory", "512MB", "--source", src, "--quiet",
			// Without it gcloud asks Cloud Build for the default account, an API CloudEmu does not serve.
			"--build-service-account", "projects/" + defaultProject + "/serviceAccounts/build@" + defaultProject + ".iam.gserviceaccount.com",
		}},
		after: [][]string{{
			"gcloud", "functions", "describe", "cli-hello", "--no-gen2", "--region", "us-central1",
			"--format", "value(name.basename(),status,runtime,entryPoint,availableMemoryMb)",
		}},
		want: `^cli-hello\s+ACTIVE\s+python312\s+hello\s+512\s*$`,
	}
}

// cliWhatIfRow previews a deployment before and after a restart. az polls the
// operation itself, so a restart between the start and the poll is left to the
// state row azure/deployments/what-if.
func cliWhatIfRow(t *testing.T) cliRestartRow {
	t.Helper()

	template := filepath.Join(t.TempDir(), "template.json")

	if err := os.WriteFile(template, []byte(`{
		"$schema": "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
		"contentVersion": "1.0.0.0",
		"resources": [{
			"type": "Microsoft.Network/virtualNetworks", "apiVersion": "2023-09-01", "name": "previewed", "location": "eastus",
			"properties": {"addressSpace": {"addressPrefixes": ["10.70.0.0/16"]}}
		}]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}

	whatIf := []string{
		"az", "deployment", "group", "what-if", "-g", "cli-whatif-rg", "--template-file", template, "--no-pretty-print",
		"--query", "changes[].changeType", "-o", "tsv",
	}

	return cliRestartRow{
		name: "az-what-if", leg: servetest.LegAzure, tools: []string{"az"},
		before: [][]string{{"az", "group", "create", "-n", "cli-whatif-rg", "-l", "eastus"}, whatIf},
		after:  [][]string{whatIf},
		want:   `(?m)^Create$`,
	}
}

// cliTransactAddOne adds one to a counter in a transaction that always has
// the same client request token, so only the first call writes.
func cliTransactAddOne() []string {
	return []string{
		"aws", "dynamodb", "transact-write-items", "--client-request-token", "cli-transact-token-1", "--transact-items",
		`[{"Update":{"TableName":"cli-transact","Key":{"pk":{"S":"counter"}},` +
			`"UpdateExpression":"ADD hits :one","ExpressionAttributeValues":{":one":{"N":"1"}}}}]`,
	}
}

// cliRestartBudget bounds one TestCLIRestart row.
const cliRestartBudget = 6 * time.Minute

func runCLIRestartRows(t *testing.T, rows []cliRestartRow) {
	t.Helper()

	seen := map[string]bool{}

	for _, r := range rows {
		if seen[r.name] {
			t.Fatalf("row %s is listed twice", r.name)
		}

		seen[r.name] = true
	}

	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			clouds, err := cliClouds(r.tools)
			if err != nil {
				t.Fatal(err)
			}

			opts := []servetest.Option{servetest.WithLeg(r.leg), servetest.WithProviders(clouds...), servetest.WithPersist("scheduled")}
			if r.enforceAuth {
				opts = append(opts, servetest.WithEnforceAuth(""))
			}

			inst := servetest.Start(t, opts...)

			servetest.Expect(t, r.gap, r.name, func() error { return runCLIRestart(t, inst, r) })
		})
	}
}

// cliTool is a CLI a TestCLIRestart row can use: the listener it talks to
// and how it is set up against an instance.
type cliTool struct {
	cloud servetest.Cloud
	setup func(ctx context.Context, t *testing.T, inst *servetest.Instance) (cli, error)
}

func cliRestartTools() map[string]cliTool {
	return map[string]cliTool{
		"aws": {cloud: servetest.AWS, setup: func(ctx context.Context, t *testing.T, inst *servetest.Instance) (cli, error) {
			c := awsCLI(t, inst)
			if inst.AdminToken == "" {
				return c, nil
			}

			return c.withEnv("AWS_ACCESS_KEY_ID="+seededAWSKey.id, "AWS_SECRET_ACCESS_KEY="+seededAWSKey.secret), seedAWSKey(ctx, inst)
		}},
		"az": {cloud: servetest.Azure, setup: func(ctx context.Context, t *testing.T, inst *servetest.Instance) (cli, error) {
			if err := ensureAzureSubscription(ctx, inst, azureSub); err != nil {
				return cli{}, err
			}

			return azCLI(ctx, t, inst)
		}},
		"curl": {cloud: servetest.AWS, setup: func(_ context.Context, t *testing.T, inst *servetest.Instance) (cli, error) {
			return cli{path: servetest.RequireTool(t, "curl"), env: servetest.CLIEnv(t, inst, servetest.AWS)}, nil
		}},
		"gcloud": {cloud: servetest.GCP, setup: func(ctx context.Context, t *testing.T, inst *servetest.Instance) (cli, error) {
			c, err := gcloudCLI(ctx, t, inst)
			if err != nil || inst.AdminToken == "" {
				return c, err
			}

			token, err := gcpAccessToken(ctx, inst, "cli-token")

			return c.withEnv("CLOUDSDK_AUTH_ACCESS_TOKEN=" + token), err
		}},
	}
}

// cliClouds maps a row's tools to the listeners it needs.
func cliClouds(tools []string) ([]servetest.Cloud, error) {
	known := cliRestartTools()

	var clouds []servetest.Cloud

	for _, name := range tools {
		tool, ok := known[name]
		if !ok {
			return nil, fmt.Errorf("%w: TestCLIRestart has no setup for tool %q", errUnexpected, name)
		}

		if !slices.Contains(clouds, tool.cloud) {
			clouds = append(clouds, tool.cloud)
		}
	}

	return clouds, nil
}

// cliTools sets up every tool of a row against inst.
func cliTools(ctx context.Context, t *testing.T, inst *servetest.Instance, tools []string) (map[string]cli, error) {
	known := cliRestartTools()
	out := map[string]cli{}

	for _, name := range tools {
		c, err := known[name].setup(ctx, t, inst)
		if err != nil {
			return nil, err
		}

		out[name] = c
	}

	return out, nil
}

func runCLIRestart(t *testing.T, inst *servetest.Instance, r cliRestartRow) error {
	ctx, cancel := context.WithTimeout(t.Context(), cliRestartBudget)
	defer cancel()

	tools, err := cliTools(ctx, t, inst, r.tools)
	if err != nil {
		return err
	}

	started, err := runCLISteps(ctx, tools, r.before)
	if err != nil {
		return err
	}

	if r.handOver != nil {
		if err := r.handOver(started, tools); err != nil {
			return err
		}
	}

	inst.Restart(servetest.StopGraceful)

	after := make([][]string, len(r.after))
	for i, step := range r.after {
		after[i] = slices.Clone(step)
		for j, arg := range step {
			after[i][j] = strings.ReplaceAll(arg, cliBeforeOutput, strings.TrimSpace(started))
		}
	}

	out, err := runCLISteps(ctx, tools, after)
	if err != nil {
		return fmt.Errorf("after the restart: %w", err)
	}

	if !regexp.MustCompile(r.want).MatchString(out) {
		return fmt.Errorf("%w: after the restart %s printed %q, want %s", errUnexpected, strings.Join(r.after[len(r.after)-1], " "), out, r.want)
	}

	return nil
}

// cliOutput, in an argument of a step, is replaced by the output of the step
// before it, for an id the server makes up.
const cliOutput = "{output}"

// runCLISteps runs the calls in order and returns the output of the last.
func runCLISteps(ctx context.Context, tools map[string]cli, steps [][]string) (string, error) {
	var out string

	for _, step := range steps {
		c, ok := tools[step[0]]
		if !ok {
			return "", fmt.Errorf("%w: step %v uses a tool the row does not list", errUnexpected, step)
		}

		args := slices.Clone(step[1:])
		for i := range args {
			args[i] = strings.ReplaceAll(args[i], cliOutput, strings.TrimSpace(out))
		}

		var err error
		if out, err = c.ok(ctx, args...); err != nil {
			return "", err
		}
	}

	return out, nil
}

// cliRun is how one CLI call ended.
type cliRun struct {
	out, errOut string
	code        int
}

// cliTimeout bounds one CLI call; az is the slowest.
const cliTimeout = 3 * time.Minute

// runTool runs a CLI with env. A non-zero exit is returned in cliRun, not as
// an error.
func runTool(ctx context.Context, env []string, path string, args ...string) (cliRun, error) {
	ctx, cancel := context.WithTimeout(ctx, cliTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = env

	var out, errOut bytes.Buffer

	cmd.Stdout, cmd.Stderr = &out, &errOut

	err := cmd.Run()

	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return cliRun{out: out.String(), errOut: errOut.String(), code: exitErr.ExitCode()}, nil
	}

	return cliRun{out: out.String(), errOut: errOut.String()}, err
}

// cli runs one tool with a fixed environment and fails on a non-zero exit
// unless the call says otherwise.
type cli struct {
	path string
	env  []string
}

// withEnv returns c with extra environment, which wins over what c has.
func (c cli) withEnv(kv ...string) cli {
	return cli{path: c.path, env: slices.Concat(c.env, kv)}
}

func (c cli) ok(ctx context.Context, args ...string) (string, error) {
	r, err := runTool(ctx, c.env, c.path, args...)
	if err != nil {
		return "", err
	}

	if r.code != 0 {
		return "", fmt.Errorf("%w: %s %s exited %d: %s", errUnexpected, filepath.Base(c.path), strings.Join(args, " "), r.code, r.errOut)
	}

	return r.out, nil
}

func (c cli) json(ctx context.Context, v any, args ...string) error {
	out, err := c.ok(ctx, args...)
	if err != nil {
		return err
	}

	if err := json.Unmarshal([]byte(out), v); err != nil {
		return fmt.Errorf("%s: %w: %s", strings.Join(args, " "), err, out)
	}

	return nil
}

func (c cli) fails(ctx context.Context, args ...string) (cliRun, error) {
	r, err := runTool(ctx, c.env, c.path, args...)
	if err != nil {
		return r, err
	}

	if r.code == 0 {
		return r, fmt.Errorf("%w: %s %s succeeded", errUnexpected, filepath.Base(c.path), strings.Join(args, " "))
	}

	return r, nil
}

// awsCLI is the aws CLI aimed at inst with no pager.
func awsCLI(t *testing.T, inst *servetest.Instance) cli {
	return cli{path: servetest.RequireTool(t, "aws"), env: append(servetest.CLIEnv(t, inst, servetest.AWS), "AWS_PAGER=")}
}

// cliAWS is CL1: s3, dynamodb, sqs, ec2 and cloudwatch through the aws CLI, and the exit
// code and message for a bucket that does not exist.
func cliAWS(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	aws := awsCLI(t, inst)

	for _, step := range []func(context.Context, *testing.T, cli) error{cliS3, cliDynamoDB, cliSQS, cliEC2, cliCloudWatch} {
		if err := step(ctx, t, aws); err != nil {
			return err
		}
	}

	r, err := aws.fails(ctx, "s3", "ls", "s3://cl1-missing")
	if err != nil {
		return err
	}

	// aws CLI v2 exits 254 when the service answered with an error.
	if r.code != 254 || !strings.Contains(r.errOut, "NoSuchBucket") {
		return fmt.Errorf("%w: s3 ls of a missing bucket exited %d: %s", errUnexpected, r.code, r.errOut)
	}

	return nil
}

// cliS3HeadMissing: a HEAD answer has no body, so the aws CLI prints the status
// and its reason instead of an error code.
func cliS3HeadMissing(t *testing.T, inst *servetest.Instance) error {
	if _, err := awsCLI(t, inst).ok(t.Context(), "s3api", "create-bucket", "--bucket", "head-missing"); err != nil {
		return err
	}

	r, err := awsCLI(t, inst).fails(t.Context(), "s3api", "head-object", "--bucket", "head-missing", "--key", "nope")
	if err != nil {
		return err
	}

	if r.code != 254 || !strings.Contains(r.errOut, "(404)") || !strings.Contains(r.errOut, "Not Found") {
		return fmt.Errorf("%w: head-object of a missing key exited %d: %s", errUnexpected, r.code, r.errOut)
	}

	return nil
}

// cliCloudTrailFailed: cloudtrail lookup-events shows a failed call with its
// error code.
func cliCloudTrailFailed(t *testing.T, inst *servetest.Instance) error {
	if err := cliAWSError("ResourceNotFoundException", "dynamodb", "delete-table", "--table-name", "nope")(t, inst); err != nil {
		return err
	}

	out, err := awsCLI(t, inst).ok(t.Context(), "cloudtrail", "lookup-events",
		"--lookup-attributes", "AttributeKey=EventName,AttributeValue=DeleteTable", "--query", "Events[0].CloudTrailEvent", "--output", "text")
	if err != nil {
		return err
	}

	if !strings.Contains(out, `"errorCode":"ResourceNotFoundException"`) {
		return fmt.Errorf("%w: no errorCode on the failed DeleteTable: %s", errUnexpected, out)
	}

	return nil
}

// cliAWSError is an aws CLI call that fails with the service error code.
func cliAWSError(code string, args ...string) func(t *testing.T, inst *servetest.Instance) error {
	return func(t *testing.T, inst *servetest.Instance) error {
		r, err := awsCLI(t, inst).fails(t.Context(), args...)
		if err != nil {
			return err
		}

		if r.code != 254 || !strings.Contains(r.errOut, "("+code+")") {
			return fmt.Errorf("%w: aws %s exited %d: %s", errUnexpected, strings.Join(args, " "), r.code, r.errOut)
		}

		return nil
	}
}

// cliSQSThrottled is a throttled send: the aws CLI prints the documented code.
func cliSQSThrottled(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	queue, err := awsCLI(t, inst).ok(ctx, "sqs", "create-queue", "--queue-name", "throttled", "--query", "QueueUrl", "--output", "text")
	if err != nil {
		return err
	}

	if err := inst.Admin().Inject(ctx, &servetest.Fault{Native: "sqs", Code: "Throttled", Message: "injected throttle"}); err != nil {
		return err
	}

	return cliAWSError("RequestThrottled", "sqs", "send-message", "--queue-url", strings.TrimSpace(queue), "--message-body", "m")(t, inst)
}

func cliS3(ctx context.Context, t *testing.T, aws cli) error {
	file := filepath.Join(t.TempDir(), "k.txt")
	if err := os.WriteFile(file, []byte("cl1 body"), 0o600); err != nil {
		return err
	}

	for _, args := range [][]string{
		{"s3", "mb", "s3://cl1-bucket"},
		{"s3", "cp", file, "s3://cl1-bucket/dir/k.txt"},
	} {
		if _, err := aws.ok(ctx, args...); err != nil {
			return err
		}
	}

	ls, err := aws.ok(ctx, "s3", "ls", "s3://cl1-bucket/dir/")
	if err != nil {
		return err
	}

	if !strings.Contains(ls, "k.txt") {
		return fmt.Errorf("%w: s3 ls = %q, want k.txt", errUnexpected, ls)
	}

	for _, args := range [][]string{
		{"s3", "rm", "s3://cl1-bucket/dir/k.txt"},
		{"s3", "rb", "s3://cl1-bucket"},
	} {
		if _, err := aws.ok(ctx, args...); err != nil {
			return err
		}
	}

	return nil
}

func cliDynamoDB(ctx context.Context, _ *testing.T, aws cli) error {
	if _, err := aws.ok(ctx, "dynamodb", "create-table", "--table-name", "cl1",
		"--attribute-definitions", "AttributeName=pk,AttributeType=S", "--key-schema", "AttributeName=pk,KeyType=HASH",
		"--billing-mode", "PAY_PER_REQUEST"); err != nil {
		return err
	}

	if _, err := aws.ok(ctx, "dynamodb", "put-item", "--table-name", "cl1", "--item", `{"pk":{"S":"a"},"v":{"S":"cl1-value"}}`); err != nil {
		return err
	}

	var got struct {
		Item map[string]map[string]string
	}

	if err := aws.json(ctx, &got, "dynamodb", "get-item", "--table-name", "cl1", "--key", `{"pk":{"S":"a"}}`, "--output", "json"); err != nil {
		return err
	}

	if got.Item["v"]["S"] != "cl1-value" {
		return fmt.Errorf("%w: get-item = %+v", errUnexpected, got.Item)
	}

	return nil
}

func cliSQS(ctx context.Context, _ *testing.T, aws cli) error {
	var q struct{ QueueUrl string }

	if err := aws.json(ctx, &q, "sqs", "create-queue", "--queue-name", "cl1", "--output", "json"); err != nil {
		return err
	}

	if _, err := aws.ok(ctx, "sqs", "send-message", "--queue-url", q.QueueUrl, "--message-body", "cl1-hello"); err != nil {
		return err
	}

	var msgs struct{ Messages []struct{ Body string } }

	if err := aws.json(ctx, &msgs, "sqs", "receive-message", "--queue-url", q.QueueUrl, "--output", "json"); err != nil {
		return err
	}

	if len(msgs.Messages) != 1 || msgs.Messages[0].Body != "cl1-hello" {
		return fmt.Errorf("%w: receive-message = %+v", errUnexpected, msgs)
	}

	return nil
}

// cliCloudWatch puts a metric and reads its sum back with get-metric-data.
func cliCloudWatch(ctx context.Context, _ *testing.T, aws cli) error {
	now := time.Now().UTC()

	if _, err := aws.ok(ctx, "cloudwatch", "put-metric-data", "--namespace", "CL1", "--metric-data",
		"MetricName=Orders,Dimensions=[{Name=Shop,Value=a}],Values=[1,2],Counts=[3,1],Unit=Count"); err != nil {
		return err
	}

	const query = `[{"Id":"m","MetricStat":{"Metric":{"Namespace":"CL1","MetricName":"Orders",` +
		`"Dimensions":[{"Name":"Shop","Value":"a"}]},"Period":86400,"Stat":"Sum"}}]`

	var got struct {
		MetricDataResults []struct{ Values []float64 }
	}

	if err := aws.json(ctx, &got, "cloudwatch", "get-metric-data", "--metric-data-queries", query, "--output", "json",
		"--start-time", now.Add(-time.Hour).Format(time.RFC3339), "--end-time", now.Add(time.Hour).Format(time.RFC3339)); err != nil {
		return err
	}

	if len(got.MetricDataResults) != 1 || !slices.Equal(got.MetricDataResults[0].Values, []float64{5}) {
		return fmt.Errorf("%w: get-metric-data = %+v, want one sum of 5", errUnexpected, got)
	}

	return nil
}

func cliEC2(ctx context.Context, _ *testing.T, aws cli) error {
	var vpc struct{ Vpc struct{ VpcId string } }

	if err := aws.json(ctx, &vpc, "ec2", "create-vpc", "--cidr-block", "10.70.0.0/16", "--output", "json"); err != nil {
		return err
	}

	var desc struct {
		Vpcs []struct{ VpcId, CidrBlock string }
	}

	if err := aws.json(ctx, &desc, "ec2", "describe-vpcs", "--vpc-ids", vpc.Vpc.VpcId, "--output", "json"); err != nil {
		return err
	}

	if len(desc.Vpcs) != 1 || desc.Vpcs[0].CidrBlock != "10.70.0.0/16" {
		return fmt.Errorf("%w: describe-vpcs = %+v", errUnexpected, desc)
	}

	return nil
}

// cl2Deployment is the deployment CL2 applies.
const cl2Deployment = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: cl2
  labels: {app: cl2}
spec:
  replicas: 1
  selector:
    matchLabels: {app: cl2}
  template:
    metadata:
      labels: {app: cl2}
    spec:
      containers:
      - name: web
        image: nginx:1.27
`

// cl2CRD is the crd.yaml of CL2.
const cl2CRD = `apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: widgets.example.com
spec:
  group: example.com
  scope: Namespaced
  names: {plural: widgets, singular: widget, kind: Widget, listKind: WidgetList}
  versions:
  - name: v1
    served: true
    storage: true
    schema:
      openAPIV3Schema: {type: object, x-kubernetes-preserve-unknown-fields: true}
`

// cliKubectl is CL2: an EKS cluster from the aws CLI and `aws eks
// update-kubeconfig`, then kubectl as a user runs it, one sub-case per
// command.
func cliKubectl(t *testing.T, inst *servetest.Instance) error {
	kubectl, err := kubectlCLI(t, inst, "cl2")
	if err != nil {
		return err
	}

	var failed []string

	for _, sc := range []struct {
		name string
		run  func(context.Context, *testing.T, cli) error
	}{
		{"apply-deploy-yaml", cliKubectlApply},
		{"explain-deployment", cliKubectlExplain},
		{"explain-crd", cliKubectlExplainCRD},
		{"get-wide", cliKubectlGetWide},
		{"get-watch", cliKubectlGetWatch},
	} {
		t.Run(sc.name, func(t *testing.T) {
			servetest.Expect(t, nil, "CL2/"+sc.name, func() error { return sc.run(t.Context(), t, kubectl) })

			if t.Failed() {
				failed = append(failed, sc.name)
			}
		})
	}

	if len(failed) > 0 {
		return fmt.Errorf("%w: CL2 sub-cases failed: %s", errUnexpected, strings.Join(failed, ", "))
	}

	return nil
}

// kubectlCLI creates an EKS cluster with the aws CLI and returns kubectl with
// the kubeconfig aws writes for it.
func kubectlCLI(t *testing.T, inst *servetest.Instance, cluster string) (cli, error) {
	ctx := t.Context()
	aws := awsCLI(t, inst)
	kubectl := cli{path: servetest.RequireTool(t, "kubectl"), env: aws.env}

	if _, err := aws.ok(ctx, "eks", "create-cluster", "--name", cluster, "--role-arn", "arn:aws:iam::000000000000:role/eks-cluster",
		"--resources-vpc-config", "subnetIds=subnet-1"); err != nil {
		return cli{}, err
	}

	_, err := aws.ok(ctx, "eks", "update-kubeconfig", "--name", cluster)

	return kubectl, err
}

// cliKubectlMissingConfigMap: kubectl prints the Status message as it is.
func cliKubectlMissingConfigMap(t *testing.T, inst *servetest.Instance) error {
	kubectl, err := kubectlCLI(t, inst, "cl2-missing")
	if err != nil {
		return err
	}

	r, err := kubectl.fails(t.Context(), "get", "cm", "nope")
	if err != nil {
		return err
	}

	if want := `Error from server (NotFound): configmaps "nope" not found`; strings.TrimSpace(r.errOut) != want {
		return fmt.Errorf("%w: kubectl get cm nope printed %q, want %q", errUnexpected, r.errOut, want)
	}

	return nil
}

// cliKubectlApply is CL2/apply-deploy-yaml: `kubectl apply -f deploy.yaml`
// creates the deployment, its pod runs, and deleting it removes the pod.
func cliKubectlApply(ctx context.Context, t *testing.T, kubectl cli) error {
	manifest := filepath.Join(t.TempDir(), "deploy.yaml")
	if err := os.WriteFile(manifest, []byte(cl2Deployment), 0o600); err != nil {
		return err
	}

	if _, err := kubectl.ok(ctx, "apply", "-f", manifest); err != nil {
		return err
	}

	if err := waitPhase(ctx, kubectl, "Running"); err != nil {
		return err
	}

	if _, err := kubectl.ok(ctx, "delete", "deployment", "cl2", "--wait=true"); err != nil {
		return err
	}

	return waitPhase(ctx, kubectl, "")
}

// cliKubectlExplain is CL2/explain-deployment: `kubectl explain` prints the
// kind, its description and its fields.
func cliKubectlExplain(ctx context.Context, _ *testing.T, kubectl cli) error {
	return wantExplain(ctx, kubectl, "deployment",
		`(?m)^GROUP: +apps$`, `(?m)^KIND: +Deployment$`, `(?m)^VERSION: +v1$`,
		`Deployment enables declarative updates for Pods and ReplicaSets`,
		`(?m)^  apiVersion\t<string>$`, `(?m)^  spec\t<Object>$`, `(?m)^  status\t<Object>$`)
}

// cliKubectlExplainCRD is CL2/explain-crd: a kind added by a CRD can be
// explained too.
func cliKubectlExplainCRD(ctx context.Context, t *testing.T, kubectl cli) error {
	manifest := filepath.Join(t.TempDir(), "crd.yaml")
	if err := os.WriteFile(manifest, []byte(cl2CRD), 0o600); err != nil {
		return err
	}

	if _, err := kubectl.ok(ctx, "apply", "-f", manifest); err != nil {
		return err
	}

	if _, err := kubectl.ok(ctx, "wait", "--for=condition=Established", "crd/widgets.example.com", "--timeout=30s"); err != nil {
		return err
	}

	return wantExplain(ctx, kubectl, "widgets.example.com",
		`(?m)^GROUP: +example\.com$`, `(?m)^KIND: +Widget$`, `(?m)^VERSION: +v1$`, `(?m)^  metadata\t<Object>$`)
}

// cliKubectlGetWide is CL2/get-wide: `kubectl get -o wide` prints the columns
// kubectl shows for a pod only in the wide table, with the pod's node and IP.
func cliKubectlGetWide(ctx context.Context, _ *testing.T, kubectl cli) error {
	if err := runCL2Pod(ctx, kubectl, "cl2-wide"); err != nil {
		return err
	}

	out, err := kubectl.ok(ctx, "get", "pod", "cl2-wide", "-o", "wide")
	if err != nil {
		return err
	}

	want := `^NAME +READY +STATUS +RESTARTS +AGE +IP +NODE +NOMINATED NODE +READINESS GATES\n` +
		`cl2-wide +1/1 +Running +0 +\S+ +\d+\.\d+\.\d+\.\d+ +[^\s<]\S* +<none> +<none>\n$`
	if !regexp.MustCompile(want).MatchString(out) {
		return fmt.Errorf("%w: kubectl get -o wide printed %q, want %s", errUnexpected, out, want)
	}

	return nil
}

// cliKubectlGetWatch is CL2/get-watch: `kubectl get -w` prints the table of
// the pods there are, then a row for a pod created and one for a pod deleted
// while it watches.
func cliKubectlGetWatch(ctx context.Context, _ *testing.T, kubectl cli) error {
	if err := runCL2Pod(ctx, kubectl, "cl2-watch-a"); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, cliTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, kubectl.path, "get", "pods", "-w", "--output-watch-events")
	cmd.Env = kubectl.env

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}

	if err := cmd.Start(); err != nil {
		return err
	}

	defer func() {
		cancel()

		_ = cmd.Wait() // it ends with the kill
	}()

	lines := bufio.NewScanner(stdout)

	if err := waitLine(lines, `^EVENT +NAME +READY +STATUS +RESTARTS +AGE$`); err != nil {
		return err
	}

	if err := waitLine(lines, `^ADDED +cl2-watch-a +1/1 +Running `); err != nil {
		return err
	}

	if err := runCL2Pod(ctx, kubectl, "cl2-watch-b"); err != nil {
		return err
	}

	if err := waitLine(lines, `^(ADDED|MODIFIED) +cl2-watch-b +1/1 +Running `); err != nil {
		return err
	}

	if _, err := kubectl.ok(ctx, "delete", "pod", "cl2-watch-a"); err != nil {
		return err
	}

	return waitLine(lines, `^DELETED +cl2-watch-a `)
}

// runCL2Pod creates a pod and waits until it runs.
func runCL2Pod(ctx context.Context, kubectl cli, name string) error {
	if _, err := kubectl.ok(ctx, "run", name, "--image=nginx:1.27", "--restart=Never"); err != nil {
		return err
	}

	_, err := kubectl.ok(ctx, "wait", "--for=condition=Ready", "pod/"+name, "--timeout=60s")

	return err
}

// waitLine reads lines until one matches pattern.
func waitLine(lines *bufio.Scanner, pattern string) error {
	re := regexp.MustCompile(pattern)

	var read []string

	for lines.Scan() {
		if re.MatchString(lines.Text()) {
			return nil
		}

		read = append(read, lines.Text())
	}

	return fmt.Errorf("%w: kubectl get -w ended with no line %s after %q", errUnexpected, pattern, read)
}

// wantExplain runs `kubectl explain` and checks its output against patterns.
func wantExplain(ctx context.Context, kubectl cli, resource string, patterns ...string) error {
	out, err := kubectl.ok(ctx, "explain", resource)
	if err != nil {
		return err
	}

	for _, p := range patterns {
		if !regexp.MustCompile(p).MatchString(out) {
			return fmt.Errorf("%w: kubectl explain %s has no match for %s:\n%s", errUnexpected, resource, p, out)
		}
	}

	return nil
}

// waitPhase polls the phases of the cl2 pods until they are want ("" means
// no pod).
func waitPhase(ctx context.Context, kubectl cli, want string) error {
	var got string

	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
		out, err := kubectl.ok(ctx, "get", "pods", "-l", "app=cl2", "-o", "jsonpath={.items[*].status.phase}")
		if err != nil {
			return err
		}

		if got = strings.TrimSpace(out); got == want {
			return nil
		}
	}

	return fmt.Errorf("%w: cl2 pod phases %q, want %q", errUnexpected, got, want)
}

// Azure identities az logs in with: the emulator accepts any service
// principal secret.
const (
	azAppID  = "00000000-0000-0000-0000-000000000001"
	azTenant = "11111111-1111-1111-1111-111111111111"
)

// cliAz is CL4: the az CLI through the loopback proxy registers the emulator
// as a cloud, logs in, and manages a resource group, a storage account and a
// VNet.
func cliAz(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	if err := ensureAzureSubscription(ctx, inst, azureSub); err != nil {
		return err
	}

	az, err := azCLI(ctx, t, inst)
	if err != nil {
		return err
	}

	for _, args := range [][]string{
		{"group", "create", "-n", "cl4-rg", "-l", "eastus"},
		{"group", "show", "-n", "cl4-rg"},
		{"storage", "account", "create", "-n", "cl4account", "-g", "cl4-rg", "-l", "eastus", "--sku", "Standard_LRS"},
		{"network", "vnet", "create", "-n", "cl4-vnet", "-g", "cl4-rg", "--address-prefix", "10.80.0.0/16"},
	} {
		if _, err := az.ok(ctx, args...); err != nil {
			return err
		}
	}

	var groups []struct{ Name string }

	if err := az.json(ctx, &groups, "group", "list", "-o", "json"); err != nil {
		return err
	}

	if !containsName(groups, "cl4-rg") {
		return fmt.Errorf("%w: group list = %+v, want cl4-rg", errUnexpected, groups)
	}

	if _, err := az.ok(ctx, "group", "delete", "-n", "cl4-rg", "--yes"); err != nil {
		return err
	}

	r, err := az.fails(ctx, "group", "show", "-n", "cl4-rg")
	if err != nil {
		return err
	}

	if !strings.Contains(r.errOut, "ResourceGroupNotFound") {
		return fmt.Errorf("%w: group show after delete: %s", errUnexpected, r.errOut)
	}

	return nil
}

// cliAzSubnetInUse deletes a subnet an interface still uses: az prints the code
// Azure documents for it.
func cliAzSubnetInUse(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	if err := attachNIC(ctx, inst, newCapture(inst)); err != nil {
		return err
	}

	az, err := azCLI(ctx, t, inst)
	if err != nil {
		return err
	}

	r, err := az.fails(ctx, "network", "vnet", "subnet", "delete", "-n", conflictSubnet, "--vnet-name", conflictVNet, "-g", conflictRG)
	if err != nil {
		return err
	}

	if !strings.Contains(r.errOut, "InUseSubnetCannotBeDeleted") {
		return fmt.Errorf("%w: az network vnet subnet delete exited %d: %s", errUnexpected, r.code, r.errOut)
	}

	return nil
}

// cliAzVNetUnavailable shows a virtual network while the VNet service is
// down. It goes through az rest because the command group's client retries a
// 5xx ten times with a growing wait, seven minutes in all.
func cliAzVNetUnavailable(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	if err := ensureAzureSubscription(ctx, inst, azureSub); err != nil {
		return err
	}

	az, err := azCLI(ctx, t, inst)
	if err != nil {
		return err
	}

	for _, args := range [][]string{
		{"group", "create", "-n", "cl4-down-rg", "-l", "eastus"},
		{"network", "vnet", "create", "-n", "cl4-down", "-g", "cl4-down-rg", "--address-prefix", "10.81.0.0/16"},
	} {
		if _, err := az.ok(ctx, args...); err != nil {
			return err
		}
	}

	if err := inst.Admin().Inject(ctx, &servetest.Fault{Native: "vnet", Code: "Unavailable", Message: "injected outage"}); err != nil {
		return err
	}

	r, err := az.fails(ctx, "rest", "--method", "get", "--url", "/subscriptions/"+azureSub+
		"/resourceGroups/cl4-down-rg/providers/Microsoft.Network/virtualNetworks/cl4-down?api-version=2024-05-01")
	if err != nil {
		return err
	}

	if !strings.Contains(r.errOut, `"ServiceUnavailable"`) || !strings.Contains(r.errOut, "injected outage") {
		return fmt.Errorf("%w: az rest of the vnet: %s", errUnexpected, r.errOut)
	}

	return nil
}

// cliAzContainerAccountKey creates a blob container under --enforce-auth with
// the account key az reads from ARM, and fails with another key.
func cliAzContainerAccountKey(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	if err := ensureAzureSubscription(ctx, inst, azureSub); err != nil {
		return err
	}

	az, err := azCLI(ctx, t, inst)
	if err != nil {
		return err
	}

	for _, args := range [][]string{
		{"group", "create", "-n", "cl4-key-rg", "-l", "eastus"},
		{"storage", "account", "create", "-n", "cl4keyacct", "-g", "cl4-key-rg", "-l", "eastus", "--sku", "Standard_LRS"},
	} {
		if _, err := az.ok(ctx, args...); err != nil {
			return err
		}
	}

	var keys []struct{ Value string }
	if err := az.json(ctx, &keys, "storage", "account", "keys", "list", "-n", "cl4keyacct", "-g", "cl4-key-rg", "-o", "json"); err != nil {
		return err
	}

	if len(keys) == 0 {
		return fmt.Errorf("%w: storage account keys list is empty", errUnexpected)
	}

	create := []string{"storage", "container", "create", "-n", "ctr", "--account-name", "cl4keyacct", "--account-key"}
	if _, err := az.ok(ctx, append(create, keys[0].Value)...); err != nil {
		return err
	}

	r, err := az.fails(ctx, append(create, wrongDataKey)...)
	if err != nil {
		return err
	}

	if !strings.Contains(r.errOut, "AuthenticationFailed") && !strings.Contains(r.errOut, "Authentication failure") {
		return fmt.Errorf("%w: az storage container create with a wrong key: %s", errUnexpected, r.errOut)
	}

	return nil
}

func containsName(items []struct{ Name string }, name string) bool {
	for _, i := range items {
		if i.Name == name {
			return true
		}
	}

	return false
}

// cliAzKeyVaultSecretMissing: az prints the Key Vault code of a missing secret.
func cliAzKeyVaultSecretMissing(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	az, err := azCLI(ctx, t, inst)
	if err != nil {
		return err
	}

	r, err := az.fails(ctx, "keyvault", "secret", "show", "--id", "https://cl4-vault.vault.azure.net/secrets/missing")
	if err != nil {
		return err
	}

	if !strings.Contains(r.errOut, "SecretNotFound") {
		return fmt.Errorf("%w: az keyvault secret show of a missing secret: %s", errUnexpected, r.errOut)
	}

	return nil
}

// cliAzActivityFailed: monitor activity-log list shows a refused write as
// Failed.
func cliAzActivityFailed(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	if err := ensureAzureSubscription(ctx, inst, azureSub); err != nil {
		return err
	}

	az, err := azCLI(ctx, t, inst)
	if err != nil {
		return err
	}

	if _, err := az.ok(ctx, "group", "create", "-n", "cl4-failed-rg", "-l", "eastus"); err != nil {
		return err
	}

	if _, err := az.fails(ctx, "rest", "--method", "put", "--url", "/subscriptions/"+azureSub+
		"/resourceGroups/cl4-failed-rg/providers/Microsoft.Network/virtualNetworks/cl4-failed?api-version=2024-05-01",
		"--body", `{"location":"eastus","properties":{"addressSpace":{"addressPrefixes":["not-a-prefix"]}}}`); err != nil {
		return err
	}

	out, err := az.ok(ctx, "monitor", "activity-log", "list", "-g", "cl4-failed-rg", "--offset", "1h",
		"--query", "[?ends_with(resourceId, 'cl4-failed')].status.value", "-o", "tsv")
	if err != nil {
		return err
	}

	// az lists the newest event first.
	if got := strings.Fields(out); !slices.Equal(got, []string{"Failed", "Started"}) {
		return fmt.Errorf("%w: the refused write has the statuses %v, want Failed and Started", errUnexpected, got)
	}

	return nil
}

// azCLI sets up az the way the kit's e2e.sh does: no instance discovery, the
// emulator registered as the active cloud, a service principal login. Every
// HTTPS tunnel goes through the loopback proxy to the Azure listener. It
// stops when a cloud endpoint az would use is not the emulator.
func azCLI(ctx context.Context, t *testing.T, inst *servetest.Instance) (cli, error) {
	proxy := servetest.StartAzureCLIProxy(t, inst)
	t.Cleanup(func() { t.Logf("hosts az asked the proxy for: %v", proxy.Hosts()) })

	az := cli{path: servetest.RequireTool(t, "az"), env: append(servetest.CLIEnv(t, inst, servetest.Azure),
		"HTTPS_PROXY="+proxy.URL, "HTTP_PROXY="+proxy.URL, "https_proxy="+proxy.URL, "http_proxy="+proxy.URL,
		"AZURE_CORE_COLLECT_TELEMETRY=false", "AZURE_CORE_NO_COLOR=1", "AZURE_CORE_ONLY_SHOW_ERRORS=true")}

	arm := inst.URL[servetest.Azure]

	for _, args := range [][]string{
		{"config", "set", "core.instance_discovery=false"},
		{"cloud", "register", "-n", "cloudemu", "--endpoint-resource-manager", arm + "/"},
		{"cloud", "set", "-n", "cloudemu"},
	} {
		if _, err := az.ok(ctx, args...); err != nil {
			return cli{}, err
		}
	}

	for _, k := range []string{"resourceManager", "activeDirectory"} {
		u, err := az.ok(ctx, "cloud", "show", "--query", "endpoints."+k, "-o", "tsv")
		if err != nil {
			return cli{}, err
		}

		if !strings.HasPrefix(strings.TrimSpace(u), arm) {
			t.Fatalf("STOP: az %s endpoint is %q, not the emulator %s", k, strings.TrimSpace(u), arm)
		}
	}

	if _, err := az.ok(ctx, "login", "--service-principal", "-u", azAppID, "-p", "fake", "--tenant", azTenant); err != nil {
		return cli{}, err
	}

	return az, nil
}

// gcloudCLI returns gcloud aimed at inst: a private config dir on every call,
// a fake token and an endpoint override per API the rows use. An API without
// an override goes through a proxy that ends at inst.
func gcloudCLI(ctx context.Context, t *testing.T, inst *servetest.Instance) (cli, error) {
	t.Helper()

	gcp := inst.URL[servetest.GCP]
	gcloud := cli{path: servetest.RequireTool(t, "gcloud"), env: append(servetest.CLIEnv(t, inst, servetest.GCP),
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_PUBSUB="+gcp+"/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_CLOUDFUNCTIONS="+gcp+"/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_REDIS="+gcp+"/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_FILE="+gcp+"/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_STORAGE="+gcp+"/storage/v1/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_IAM="+gcp+"/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_CLOUDBILLING="+gcp+"/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_CLOUDASSET="+gcp+"/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_CLOUDRESOURCEMANAGER="+gcp+"/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_SQL="+gcp+"/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_COMPUTE="+gcp+"/compute/v1/",
		"CLOUDSDK_CORE_DISABLE_USAGE_REPORTING=true",
		"CLOUDSDK_COMPONENT_MANAGER_DISABLE_UPDATE_CHECK=true")}
	gcloud.env = append(gcloud.env, servetest.GcloudProxyEnv(t, inst)...)

	// The config dir is private, so it holds no account; stop if it does.
	account, err := gcloud.ok(ctx, "config", "list", "--format=value(core.account)")
	if err != nil {
		return cli{}, err
	}

	if strings.TrimSpace(account) != "" {
		t.Fatalf("STOP: gcloud sees account %q in its private config", strings.TrimSpace(account))
	}

	return gcloud, nil
}

// cliGcloudMissingBucket lists a bucket that does not exist: gcloud reads the
// 404 and names the bucket.
func cliGcloudMissingBucket(t *testing.T, inst *servetest.Instance) error {
	gcloud, err := gcloudCLI(t.Context(), t, inst)
	if err != nil {
		return err
	}

	r, err := gcloud.fails(t.Context(), "storage", "ls", "gs://nope")
	if err != nil {
		return err
	}

	if !strings.Contains(r.errOut, "gs://nope not found: 404") {
		return fmt.Errorf("%w: gcloud storage ls exited %d: %s", errUnexpected, r.code, r.errOut)
	}

	return nil
}

// cliGcloudTopicUnknownProject creates a topic in a project nobody created.
func cliGcloudTopicUnknownProject(t *testing.T, inst *servetest.Instance) error {
	gcloud, err := gcloudCLI(t.Context(), t, inst)
	if err != nil {
		return err
	}

	r, err := gcloud.fails(t.Context(), "pubsub", "topics", "create", "cl5-lost", "--project=nope-project")
	if err != nil {
		return fmt.Errorf("%w: %s", err, r.errOut)
	}

	if !strings.Contains(r.errOut, "Requested project not found or user does not have access to it (project=nope-project)") {
		return fmt.Errorf("%w: gcloud pubsub topics create exited %d: %s", errUnexpected, r.code, r.errOut)
	}

	return nil
}

// cliGcloudDeleteAttachedDisk deletes a disk an instance still uses: gcloud
// names the reason Compute documents for it.
func cliGcloudDeleteAttachedDisk(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	if err := attachDisk(ctx, inst, nil); err != nil {
		return err
	}

	gcloud, err := gcloudCLI(ctx, t, inst)
	if err != nil {
		return err
	}

	r, err := gcloud.fails(ctx, "compute", "disks", "delete", conflictDisk, "--zone="+conflictZone, "--quiet",
		"--log-http", "--project="+defaultProject)
	if err != nil {
		return err
	}

	if out := r.out + r.errOut; !strings.Contains(out, "resourceInUseByAnotherResource") {
		return fmt.Errorf("%w: gcloud compute disks delete exited %d: %s", errUnexpected, r.code, out)
	}

	return nil
}

// cliGcloud is CL5: gcloud creates and lists Pub/Sub topics and Cloud Storage
// buckets in the default project, changes a firewall rule, and updates a
// custom IAM role.
func cliGcloud(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	gcloud, err := gcloudCLI(ctx, t, inst)
	if err != nil {
		return err
	}

	for _, args := range [][]string{
		{"pubsub", "topics", "create", "cl5-topic"},
		{"storage", "buckets", "create", "gs://cl5-bucket"},
	} {
		if _, err := gcloud.ok(ctx, args...); err != nil {
			return err
		}
	}

	topics, err := gcloud.ok(ctx, "pubsub", "topics", "list", "--format=value(name)")
	if err != nil {
		return err
	}

	if !strings.Contains(topics, "projects/"+defaultProject+"/topics/cl5-topic") {
		return fmt.Errorf("%w: topics list = %q", errUnexpected, topics)
	}

	buckets, err := gcloud.ok(ctx, "storage", "ls")
	if err != nil {
		return err
	}

	if !strings.Contains(buckets, "gs://cl5-bucket/") {
		return fmt.Errorf("%w: storage ls = %q", errUnexpected, buckets)
	}

	if err := gcloudUpdatesRole(ctx, gcloud, inst.URL[servetest.GCP]); err != nil {
		return err
	}

	if err := gcloudFirewallRules(ctx, gcloud); err != nil {
		return err
	}

	return cliGcloudStorageCp(t, gcloud)
}

// gcloudFirewallRules creates, updates and deletes a firewall rule on the
// default network and reads it back between the steps.
func gcloudFirewallRules(ctx context.Context, gcloud cli) error {
	rules := func(args ...string) (string, error) {
		return gcloud.ok(ctx, append([]string{"compute", "firewall-rules"}, args...)...)
	}
	show := func(want string) error {
		got, err := rules("describe", "cl5-rule", "--format=csv[no-heading](direction,priority,allowed[0].ports[0],sourceRanges[0])")
		if err == nil && strings.TrimSpace(got) != want {
			err = fmt.Errorf("%w: firewall-rules describe = %q, want %q", errUnexpected, got, want)
		}

		return err
	}

	if _, err := rules("create", "cl5-rule", "--allow=tcp:22"); err != nil {
		return err
	}

	if err := show("INGRESS,1000,22,0.0.0.0/0"); err != nil {
		return err
	}

	if _, err := rules("update", "cl5-rule", "--priority=900", "--allow=tcp:443", "--source-ranges=10.0.0.0/8"); err != nil {
		return err
	}

	if err := show("INGRESS,900,443,10.0.0.0/8"); err != nil {
		return err
	}

	if _, err := rules("delete", "cl5-rule"); err != nil {
		return err
	}

	names, err := rules("list", "--format=value(name)")
	if err != nil {
		return err
	}

	if strings.Contains(names, "cl5-rule") || !strings.Contains(names, "default-allow-ssh") {
		return fmt.Errorf("%w: firewall-rules list after the delete = %q", errUnexpected, names)
	}

	return nil
}

// gcloudUpdatesRole updates a custom role whose etag has + or /. gcloud reads
// the role and sends its etag back in URL-safe base64.
func gcloudUpdatesRole(ctx context.Context, gcloud cli, gcp string) error {
	roles := gcp + "/v1/projects/" + defaultProject + "/roles"

	for i := range 100 {
		id := "cl5Role" + strconv.Itoa(i)

		etag, err := createRole(ctx, roles, id)
		if err != nil {
			return err
		}

		if !strings.ContainsAny(etag, "+/") {
			continue
		}

		title, err := gcloud.ok(ctx, "iam", "roles", "update", id, "--project="+defaultProject, "--title=after", "--format=value(title)")
		if err != nil {
			return fmt.Errorf("role with etag %s: %w", etag, err)
		}

		if strings.TrimSpace(title) != "after" {
			return fmt.Errorf("%w: roles update title = %q", errUnexpected, title)
		}

		return nil
	}

	return fmt.Errorf("%w: no role got an etag with + or /", errUnexpected)
}

// createRole creates a custom role over REST and returns its etag.
func createRole(ctx context.Context, roles, id string) (string, error) {
	body := `{"roleId":"` + id + `","role":{"title":"before","includedPermissions":["compute.instances.get"],"stage":"GA"}}`

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, roles, strings.NewReader(body))
	if err != nil {
		return "", err
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	var role struct{ Etag string }
	if err := json.NewDecoder(resp.Body).Decode(&role); err != nil {
		return "", err
	}

	if resp.StatusCode != http.StatusOK || role.Etag == "" {
		return "", fmt.Errorf("%w: create role %s: HTTP %d, etag %q", errUnexpected, id, resp.StatusCode, role.Etag)
	}

	return role.Etag, nil
}

// cliGcloudStorageCp copies a 20 MiB file, which gcloud sends as a resumable
// upload, to the bucket of cliGcloud and back.
func cliGcloudStorageCp(t *testing.T, gcloud cli) error {
	t.Helper()

	ctx := t.Context()
	dir := t.TempDir()
	up, down := filepath.Join(dir, "up.bin"), filepath.Join(dir, "down.bin")

	data := make([]byte, 20<<20)
	for i := range data {
		data[i] = byte(i * 31 >> 3)
	}

	if err := os.WriteFile(up, data, 0o600); err != nil {
		return err
	}

	for _, args := range [][]string{{up, "gs://cl5-bucket/big.bin"}, {"gs://cl5-bucket/big.bin", down}} {
		if _, err := gcloud.ok(ctx, "storage", "cp", args[0], args[1]); err != nil {
			return err
		}
	}

	got, err := os.ReadFile(down)
	if err != nil {
		return err
	}

	if !bytes.Equal(got, data) {
		return fmt.Errorf("%w: storage cp brought back %d bytes that differ from the %d sent", errUnexpected, len(got), len(data))
	}

	return nil
}
