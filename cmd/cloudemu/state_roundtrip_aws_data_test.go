//go:build unix

package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/athena"
	athenatypes "github.com/aws/aws-sdk-go-v2/service/athena/types"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/efs"
	efstypes "github.com/aws/aws-sdk-go-v2/service/efs/types"
	"github.com/aws/aws-sdk-go-v2/service/elasticache"
	cachetypes "github.com/aws/aws-sdk-go-v2/service/elasticache/types"
	"github.com/aws/aws-sdk-go-v2/service/emr"
	emrtypes "github.com/aws/aws-sdk-go-v2/service/emr/types"
	"github.com/aws/aws-sdk-go-v2/service/glue"
	gluetypes "github.com/aws/aws-sdk-go-v2/service/glue/types"
	"github.com/aws/aws-sdk-go-v2/service/keyspaces"
	keyspacestypes "github.com/aws/aws-sdk-go-v2/service/keyspaces/types"
	"github.com/aws/aws-sdk-go-v2/service/memorydb"
	memorydbtypes "github.com/aws/aws-sdk-go-v2/service/memorydb/types"
	"github.com/aws/aws-sdk-go-v2/service/opensearch"
	opensearchtypes "github.com/aws/aws-sdk-go-v2/service/opensearch/types"
	"github.com/aws/aws-sdk-go-v2/service/opensearchserverless"
	aosstypes "github.com/aws/aws-sdk-go-v2/service/opensearchserverless/types"
	"github.com/aws/aws-sdk-go-v2/service/rds"
	rdstypes "github.com/aws/aws-sdk-go-v2/service/rds/types"
	"github.com/aws/aws-sdk-go-v2/service/redshift"
	redshifttypes "github.com/aws/aws-sdk-go-v2/service/redshift/types"
	"github.com/aws/aws-sdk-go-v2/service/timestreamwrite"
	timestreamtypes "github.com/aws/aws-sdk-go-v2/service/timestreamwrite/types"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// awsDataRows are the state round-trip rows of the AWS database and analytics
// services.
func awsDataRows() []servetest.Case {
	return []servetest.Case{
		{Name: "aws/athena/workgroup", Create: athenaCreate, Read: athenaRead, Want: athenaWant()},
		{Name: "aws/emr/cluster", Create: emrCreate, Read: emrRead, Want: emrWant()},
		{Name: "aws/glue/table", Create: glueCreate, Read: glueRead, Want: glueWant()},
		{Name: "aws/redshift/cluster", Create: redshiftCreate, Read: redshiftRead, Want: redshiftWant()},
		{Name: "aws/rds/instance", Create: rdsCreate, Read: rdsRead, Want: rdsWant()},
		{Name: "aws/elasticache/replication-group", Create: cacheCreate, Read: cacheRead, Want: cacheWant()},
		{Name: "aws/memorydb/cluster", Create: memorydbCreate, Read: memorydbRead, Want: memorydbWant()},
		{Name: "aws/keyspaces/table", Create: keyspacesCreate, Read: keyspacesRead, Want: keyspacesWant()},
		{Name: "aws/timestreamwrite/table", Create: timestreamCreate, Read: timestreamRead, Want: timestreamWant()},
		{Name: "aws/opensearch/domain", Create: opensearchCreate, Read: opensearchRead, Want: opensearchWant()},
		{Name: "aws/aoss/collection", Create: aossCreate, Read: aossRead, Want: aossWant()},
		{Name: "aws/efs/file-system", Create: efsCreate, Read: efsRead, Want: efsWant()},
	}
}

// awsRowNetwork creates a VPC with one subnet in each of two zones, for the
// rows whose resource needs a network.
func awsRowNetwork(ctx context.Context, e *servetest.Env, prefix string) (vpcID string, subnetIDs []string, err error) {
	c := awsEC2(e.Inst)

	vpc, err := c.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String(prefix + ".0.0/16")})
	if err != nil {
		return "", nil, err
	}

	vpcID = aws.ToString(vpc.Vpc.VpcId)

	for i, zone := range []string{"a", "b"} {
		sub, err := c.CreateSubnet(ctx, &ec2.CreateSubnetInput{
			VpcId: aws.String(vpcID), CidrBlock: aws.String(fmt.Sprintf("%s.%d.0/24", prefix, i+1)),
			AvailabilityZone: aws.String(awsRegion + zone),
		})
		if err != nil {
			return "", nil, err
		}

		subnetIDs = append(subnetIDs, aws.ToString(sub.Subnet.SubnetId))
	}

	return vpcID, subnetIDs, nil
}

const awsRowKMSKey = "arn:aws:kms:us-east-1:000000000000:key/11111111-2222-3333-4444-555555555555"

const athenaRowGroup = "rt-workgroup"

func athenaCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := athena.NewFromConfig(awsRowConfig(e))
	group := aws.String(athenaRowGroup)

	if _, err := c.CreateWorkGroup(ctx, &athena.CreateWorkGroupInput{
		Name: group, Description: aws.String("round trip group"),
		Configuration: &athenatypes.WorkGroupConfiguration{
			ResultConfiguration: &athenatypes.ResultConfiguration{
				OutputLocation:          aws.String("s3://rt-athena/out/"),
				EncryptionConfiguration: &athenatypes.EncryptionConfiguration{EncryptionOption: athenatypes.EncryptionOptionSseS3},
			},
			EnforceWorkGroupConfiguration: aws.Bool(false), RequesterPaysEnabled: aws.Bool(true),
			BytesScannedCutoffPerQuery: aws.Int64(20_000_000),
		},
		Tags: []athenatypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	}); err != nil {
		return nil, err
	}

	query, err := c.CreateNamedQuery(ctx, &athena.CreateNamedQueryInput{
		Name: aws.String("rt-query"), Description: aws.String("counts"), Database: aws.String("default"),
		QueryString: aws.String("SELECT 1"), WorkGroup: group,
	})
	if err != nil {
		return nil, err
	}

	if _, err := c.CreatePreparedStatement(ctx, &athena.CreatePreparedStatementInput{
		StatementName: aws.String("rt_statement"), WorkGroup: group, QueryStatement: aws.String("SELECT ?"),
	}); err != nil {
		return nil, err
	}

	return servetest.Ref{"group": athenaRowGroup, "query": aws.ToString(query.NamedQueryId)}, nil
}

// athenaWant is what athenaCreate wrote, as athenaRead reports it.
func athenaWant() servetest.Observed {
	const cfg = "group.WorkGroup.Configuration."

	return servetest.Observed{
		"group.WorkGroup.Description":                                        `"round trip group"`,
		cfg + "BytesScannedCutoffPerQuery":                                   `20000000`,
		cfg + "EnforceWorkGroupConfiguration":                                `false`,
		cfg + "RequesterPaysEnabled":                                         `true`,
		cfg + "ResultConfiguration.EncryptionConfiguration.EncryptionOption": `"SSE_S3"`,
		"query.NamedQuery.QueryString":                                       `"SELECT 1"`,
		"query.NamedQuery.WorkGroup":                                         `"rt-workgroup"`,
		"statement.PreparedStatement.QueryStatement":                         `"SELECT ?"`,
		"tags.Tags.0.Value":                                                  `"prod"`,
	}
}

func athenaRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := athena.NewFromConfig(awsRowConfig(e))
	group := aws.String(r["group"])
	obs := servetest.Observed{}

	if err := seen(obs, "group")(c.GetWorkGroup(ctx, &athena.GetWorkGroupInput{WorkGroup: group})); err != nil {
		if apiCodeOf(err) == "InvalidRequestException" {
			return nil, fmt.Errorf("%w: %w", servetest.ErrNotFound, err)
		}

		return nil, err
	}

	return obs, errors.Join(
		seen(obs, "query")(c.GetNamedQuery(ctx, &athena.GetNamedQueryInput{NamedQueryId: aws.String(r["query"])})),
		seen(obs, "statement")(c.GetPreparedStatement(ctx, &athena.GetPreparedStatementInput{
			StatementName: aws.String("rt_statement"), WorkGroup: group,
		})),
		seen(obs, "tags")(c.ListTagsForResource(ctx, &athena.ListTagsForResourceInput{
			ResourceARN: aws.String("arn:aws:athena:us-east-1:000000000000:workgroup/" + r["group"]),
		})),
	)
}

func emrCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := emr.NewFromConfig(awsRowConfig(e))

	out, err := c.RunJobFlow(ctx, &emr.RunJobFlowInput{
		Name: aws.String("rt-emr"), ReleaseLabel: aws.String("emr-7.1.0"), LogUri: aws.String("s3://rt-emr/logs/"),
		ServiceRole: aws.String("EMR_DefaultRole"), JobFlowRole: aws.String("EMR_EC2_DefaultRole"),
		Applications: []emrtypes.Application{{Name: aws.String("Spark")}}, StepConcurrencyLevel: aws.Int32(3),
		Instances: &emrtypes.JobFlowInstancesConfig{
			KeepJobFlowAliveWhenNoSteps: aws.Bool(true), TerminationProtected: aws.Bool(true),
			InstanceGroups: []emrtypes.InstanceGroupConfig{
				{Name: aws.String("primary"), InstanceRole: emrtypes.InstanceRoleTypeMaster, InstanceType: aws.String("m5.xlarge"),
					InstanceCount: aws.Int32(1)},
				{Name: aws.String("core"), InstanceRole: emrtypes.InstanceRoleTypeCore, InstanceType: aws.String("m5.2xlarge"),
					InstanceCount: aws.Int32(2), Configurations: []emrtypes.Configuration{{
						Classification: aws.String("yarn-site"), Properties: map[string]string{"yarn.nodemanager.vmem-check-enabled": "false"},
					}}},
			},
		},
		Configurations: []emrtypes.Configuration{{
			Classification: aws.String("spark-defaults"), Properties: map[string]string{"spark.executor.memory": "4g"},
		}},
		Tags: []emrtypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	})
	if err != nil {
		return nil, err
	}

	if _, err := c.AddJobFlowSteps(ctx, &emr.AddJobFlowStepsInput{
		JobFlowId: out.JobFlowId,
		Steps: []emrtypes.StepConfig{{
			Name: aws.String("rt-step"), ActionOnFailure: emrtypes.ActionOnFailureContinue,
			HadoopJarStep: &emrtypes.HadoopJarStepConfig{Jar: aws.String("command-runner.jar"), Args: []string{"spark-submit", "job.py"}},
		}},
	}); err != nil {
		return nil, err
	}

	return servetest.Ref{"id": aws.ToString(out.JobFlowId)}, nil
}

// emrWant is what emrCreate wrote, as emrRead reports it.
func emrWant() servetest.Observed {
	return servetest.Observed{
		"cluster.Cluster.Name":                                              `"rt-emr"`,
		"cluster.Cluster.ReleaseLabel":                                      `"emr-7.1.0"`,
		"cluster.Cluster.LogUri":                                            `"s3://rt-emr/logs/"`,
		"cluster.Cluster.StepConcurrencyLevel":                              `3`,
		"cluster.Cluster.TerminationProtected":                              `true`,
		"cluster.Cluster.Applications.0.Name":                               `"Spark"`,
		"cluster.Cluster.Configurations.0.Properties.spark.executor.memory": `"4g"`,
		"cluster.Cluster.Tags.0.Value":                                      `"prod"`,
		"groups.InstanceGroups.1.Configurations.0.Classification":           `"yarn-site"`,

		"groups.InstanceGroups.1.Configurations.0.Properties.yarn.nodemanager.vmem-check-enabled": `"false"`,
		"groups.InstanceGroups.1.InstanceType":                                                    `"m5.2xlarge"`,
		"steps.Steps.0.Name":                                                                      `"rt-step"`,
		"steps.Steps.0.Config.Args.1":                                                             `"job.py"`,
	}
}

func emrRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := emr.NewFromConfig(awsRowConfig(e))
	id := aws.String(r["id"])
	obs := servetest.Observed{}

	if err := seen(obs, "cluster")(c.DescribeCluster(ctx, &emr.DescribeClusterInput{ClusterId: id})); err != nil {
		if apiCodeOf(err) == "InvalidRequestException" {
			return nil, fmt.Errorf("%w: %w", servetest.ErrNotFound, err)
		}

		return nil, err
	}

	return obs, errors.Join(
		seen(obs, "groups")(c.ListInstanceGroups(ctx, &emr.ListInstanceGroupsInput{ClusterId: id})),
		seen(obs, "steps")(c.ListSteps(ctx, &emr.ListStepsInput{ClusterId: id})),
	)
}

const (
	glueRowDatabase = "rt_glue_db"
	glueRowTable    = "rt_events"
	glueRowJob      = "rt-etl"
)

func glueCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := glue.NewFromConfig(awsRowConfig(e))
	database := aws.String(glueRowDatabase)

	if _, err := c.CreateDatabase(ctx, &glue.CreateDatabaseInput{
		DatabaseInput: &gluetypes.DatabaseInput{
			Name: database, Description: aws.String("round trip db"), LocationUri: aws.String("s3://rt-glue/db/"),
			Parameters: map[string]string{"owner": "data"},
		},
		Tags: map[string]string{"env": "prod"},
	}); err != nil {
		return nil, err
	}

	if _, err := c.CreateTable(ctx, &glue.CreateTableInput{
		DatabaseName: database,
		TableInput: &gluetypes.TableInput{
			Name: aws.String(glueRowTable), TableType: aws.String("EXTERNAL_TABLE"), Parameters: map[string]string{"classification": "json"},
			StorageDescriptor: &gluetypes.StorageDescriptor{
				Location: aws.String("s3://rt-glue/events/"),
				Columns: []gluetypes.Column{
					{Name: aws.String("id"), Type: aws.String("string"), Comment: aws.String("event id")},
					{Name: aws.String("at"), Type: aws.String("timestamp")},
				},
				SerdeInfo: &gluetypes.SerDeInfo{SerializationLibrary: aws.String("org.openx.data.jsonserde.JsonSerDe")},
			},
			PartitionKeys: []gluetypes.Column{{Name: aws.String("dt"), Type: aws.String("string")}},
		},
	}); err != nil {
		return nil, err
	}

	if _, err := c.CreatePartition(ctx, &glue.CreatePartitionInput{
		DatabaseName: database, TableName: aws.String(glueRowTable),
		PartitionInput: &gluetypes.PartitionInput{Values: []string{"2026-01-01"}, Parameters: map[string]string{"rows": "7"}},
	}); err != nil {
		return nil, err
	}

	if _, err := c.CreateJob(ctx, &glue.CreateJobInput{
		Name: aws.String(glueRowJob), Role: aws.String("arn:aws:iam::000000000000:role/rt-glue"), Description: aws.String("round trip job"),
		Command: &gluetypes.JobCommand{
			Name: aws.String("glueetl"), ScriptLocation: aws.String("s3://rt-glue/etl.py"), PythonVersion: aws.String("3"),
		},
		DefaultArguments: map[string]string{"--job-language": "python"}, MaxRetries: 2, Timeout: aws.Int32(30),
		GlueVersion: aws.String("4.0"), WorkerType: gluetypes.WorkerTypeG1x, NumberOfWorkers: aws.Int32(4),
		ExecutionProperty: &gluetypes.ExecutionProperty{MaxConcurrentRuns: 3}, Tags: map[string]string{"team": "data"},
	}); err != nil {
		return nil, err
	}

	return servetest.Ref{"database": glueRowDatabase, "table": glueRowTable, "job": glueRowJob}, nil
}

// glueWant is what glueCreate wrote, as glueRead reports it.
func glueWant() servetest.Observed {
	return servetest.Observed{
		"database.Database.LocationUri":                   `"s3://rt-glue/db/"`,
		"database.Database.Parameters.owner":              `"data"`,
		"table.Table.Parameters.classification":           `"json"`,
		"table.Table.PartitionKeys.0.Name":                `"dt"`,
		"table.Table.StorageDescriptor.Columns.0.Comment": `"event id"`,
		"table.Table.StorageDescriptor.Columns.1.Type":    `"timestamp"`,
		"partition.Partition.Values.0":                    `"2026-01-01"`,
		"partition.Partition.Parameters.rows":             `"7"`,
		"job.Job.Command.PythonVersion":                   `"3"`,
		"job.Job.DefaultArguments.--job-language":         `"python"`,
		"job.Job.ExecutionProperty.MaxConcurrentRuns":     `3`,
		"job.Job.MaxRetries":                              `2`,
		"job.Job.NumberOfWorkers":                         `4`,
		"tags.Tags.team":                                  `"data"`,
	}
}

func glueRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := glue.NewFromConfig(awsRowConfig(e))
	database, table := aws.String(r["database"]), aws.String(r["table"])
	obs := servetest.Observed{}

	if err := seen(obs, "table")(c.GetTable(ctx, &glue.GetTableInput{DatabaseName: database, Name: table})); err != nil {
		return nil, notFound(err, "EntityNotFoundException")
	}

	return obs, errors.Join(
		seen(obs, "database")(c.GetDatabase(ctx, &glue.GetDatabaseInput{Name: database})),
		seen(obs, "partition")(c.GetPartition(ctx, &glue.GetPartitionInput{
			DatabaseName: database, TableName: table, PartitionValues: []string{"2026-01-01"},
		})),
		seen(obs, "job")(c.GetJob(ctx, &glue.GetJobInput{JobName: aws.String(r["job"])})),
		seen(obs, "tags")(c.GetTags(ctx, &glue.GetTagsInput{
			ResourceArn: aws.String("arn:aws:glue:us-east-1:000000000000:job/" + r["job"]),
		})),
	)
}

func redshiftCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := redshift.NewFromConfig(awsRowConfig(e))
	group := aws.String("rt-redshift-params")

	if _, err := c.CreateClusterParameterGroup(ctx, &redshift.CreateClusterParameterGroupInput{
		ParameterGroupName: group, ParameterGroupFamily: aws.String("redshift-1.0"), Description: aws.String("round trip params"),
	}); err != nil {
		return nil, err
	}

	if _, err := c.ModifyClusterParameterGroup(ctx, &redshift.ModifyClusterParameterGroupInput{
		ParameterGroupName: group,
		Parameters:         []redshifttypes.Parameter{{ParameterName: aws.String("require_ssl"), ParameterValue: aws.String("true")}},
	}); err != nil {
		return nil, err
	}

	if _, err := c.CreateCluster(ctx, &redshift.CreateClusterInput{
		ClusterIdentifier: aws.String("rt-warehouse"), NodeType: aws.String("ra3.xlplus"), DBName: aws.String("analytics"),
		MasterUsername: aws.String("rtadmin"), MasterUserPassword: aws.String("Sup3rSecret"),
		ClusterType: aws.String("multi-node"), NumberOfNodes: aws.Int32(2), Port: aws.Int32(5440), Encrypted: aws.Bool(true),
		ClusterParameterGroupName: group, PreferredMaintenanceWindow: aws.String("sun:05:00-sun:05:30"),
		AutomatedSnapshotRetentionPeriod: aws.Int32(5),
		IamRoles:                         []string{"arn:aws:iam::000000000000:role/rt-redshift"},
		Tags:                             []redshifttypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	}); err != nil {
		return nil, err
	}

	if _, err := c.CreateClusterSnapshot(ctx, &redshift.CreateClusterSnapshotInput{
		ClusterIdentifier: aws.String("rt-warehouse"), SnapshotIdentifier: aws.String("rt-warehouse-snap"),
	}); err != nil {
		return nil, err
	}

	return servetest.Ref{"cluster": "rt-warehouse", "group": "rt-redshift-params", "snapshot": "rt-warehouse-snap"}, nil
}

// redshiftWant is what redshiftCreate wrote, as redshiftRead reports it.
func redshiftWant() servetest.Observed {
	const cluster = "cluster.Clusters.0."

	return servetest.Observed{
		cluster + "DBName":                                      `"analytics"`,
		cluster + "NumberOfNodes":                               `2`,
		cluster + "Endpoint.Port":                               `5440`,
		cluster + "Encrypted":                                   `true`,
		cluster + "AutomatedSnapshotRetentionPeriod":            `5`,
		cluster + "PreferredMaintenanceWindow":                  `"sun:05:00-sun:05:30"`,
		cluster + "ClusterParameterGroups.0.ParameterGroupName": `"rt-redshift-params"`,
		cluster + "IamRoles.0.IamRoleArn":                       `"arn:aws:iam::000000000000:role/rt-redshift"`,
		cluster + "Tags.0.Value":                                `"prod"`,
		"group.ParameterGroups.0.Description":                   `"round trip params"`,
		"param.require_ssl":                                     "true",
		"snapshot.Snapshots.0.NumberOfNodes":                    `2`,
	}
}

func redshiftRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := redshift.NewFromConfig(awsRowConfig(e))
	group := aws.String(r["group"])
	obs := servetest.Observed{}

	if err := seen(obs, "cluster")(c.DescribeClusters(ctx, &redshift.DescribeClustersInput{
		ClusterIdentifier: aws.String(r["cluster"]),
	})); err != nil {
		return nil, notFound(err, "ClusterNotFound")
	}

	params, err := c.DescribeClusterParameters(ctx, &redshift.DescribeClusterParametersInput{ParameterGroupName: group})
	if err != nil {
		return nil, err
	}

	for _, p := range params.Parameters {
		obs["param."+aws.ToString(p.ParameterName)] = aws.ToString(p.ParameterValue)
	}

	return obs, errors.Join(
		seen(obs, "group")(c.DescribeClusterParameterGroups(ctx, &redshift.DescribeClusterParameterGroupsInput{ParameterGroupName: group})),
		seen(obs, "snapshot")(c.DescribeClusterSnapshots(ctx, &redshift.DescribeClusterSnapshotsInput{
			SnapshotIdentifier: aws.String(r["snapshot"]),
		})),
	)
}

func rdsCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := rds.NewFromConfig(awsRowConfig(e))

	_, subnets, err := awsRowNetwork(ctx, e, "10.41")
	if err != nil {
		return nil, err
	}

	if _, err := c.CreateDBSubnetGroup(ctx, &rds.CreateDBSubnetGroupInput{
		DBSubnetGroupName: aws.String("rt-db-subnets"), DBSubnetGroupDescription: aws.String("round trip subnets"), SubnetIds: subnets,
	}); err != nil {
		return nil, err
	}

	if _, err := c.CreateDBParameterGroup(ctx, &rds.CreateDBParameterGroupInput{
		DBParameterGroupName: aws.String("rt-db-params"), DBParameterGroupFamily: aws.String("mysql8.0"),
		Description: aws.String("round trip params"),
	}); err != nil {
		return nil, err
	}

	if _, err := c.ModifyDBParameterGroup(ctx, &rds.ModifyDBParameterGroupInput{
		DBParameterGroupName: aws.String("rt-db-params"),
		Parameters: []rdstypes.Parameter{{
			ParameterName: aws.String("max_connections"), ParameterValue: aws.String("150"), ApplyMethod: rdstypes.ApplyMethodPendingReboot,
		}},
	}); err != nil {
		return nil, err
	}

	if _, err := c.CreateDBInstance(ctx, &rds.CreateDBInstanceInput{
		DBInstanceIdentifier: aws.String("rt-db"), Engine: aws.String("mysql"), EngineVersion: aws.String("8.0.39"),
		DBInstanceClass: aws.String("db.t3.medium"), AllocatedStorage: aws.Int32(50), StorageType: aws.String("gp3"),
		MasterUsername: aws.String("rtadmin"), MasterUserPassword: aws.String("sup3rsecret"), DBName: aws.String("orders"),
		DBSubnetGroupName: aws.String("rt-db-subnets"), DBParameterGroupName: aws.String("rt-db-params"),
		BackupRetentionPeriod: aws.Int32(9), MultiAZ: aws.Bool(true), StorageEncrypted: aws.Bool(true), Port: aws.Int32(3310),
		DeletionProtection: aws.Bool(true), CopyTagsToSnapshot: aws.Bool(true),
		EnableCloudwatchLogsExports: []string{"error"},
		Tags:                        []rdstypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	}); err != nil {
		return nil, err
	}

	if _, err := c.CreateDBSnapshot(ctx, &rds.CreateDBSnapshotInput{
		DBInstanceIdentifier: aws.String("rt-db"), DBSnapshotIdentifier: aws.String("rt-db-snap"),
	}); err != nil {
		return nil, err
	}

	return servetest.Ref{"instance": "rt-db", "group": "rt-db-subnets", "params": "rt-db-params", "snapshot": "rt-db-snap"}, nil
}

// rdsWant is what rdsCreate wrote, as rdsRead reports it.
func rdsWant() servetest.Observed {
	const db = "instance.DBInstances.0."

	return servetest.Observed{
		db + "AllocatedStorage":                           `50`,
		db + "BackupRetentionPeriod":                      `9`,
		db + "CopyTagsToSnapshot":                         `true`,
		db + "DBName":                                     `"orders"`,
		db + "DBParameterGroups.0.DBParameterGroupName":   `"rt-db-params"`,
		db + "DBSubnetGroup.DBSubnetGroupName":            `"rt-db-subnets"`,
		db + "DeletionProtection":                         `true`,
		db + "EnabledCloudwatchLogsExports.0":             `"error"`,
		db + "Endpoint.Port":                              `3310`,
		db + "MultiAZ":                                    `true`,
		db + "StorageEncrypted":                           `true`,
		db + "TagList.0.Value":                            `"prod"`,
		"group.DBSubnetGroups.0.DBSubnetGroupDescription": `"round trip subnets"`,
		"params.Parameters.0.ParameterValue":              `"150"`,
		"snapshot.DBSnapshots.0.AllocatedStorage":         `50`,
		"snapshot.DBSnapshots.0.TagList.0.Value":          `"prod"`,
	}
}

func rdsRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := rds.NewFromConfig(awsRowConfig(e))
	obs := servetest.Observed{}

	if err := seen(obs, "instance")(c.DescribeDBInstances(ctx, &rds.DescribeDBInstancesInput{
		DBInstanceIdentifier: aws.String(r["instance"]),
	})); err != nil {
		return nil, notFound(err, "DBInstanceNotFound")
	}

	return obs, errors.Join(
		seen(obs, "group")(c.DescribeDBSubnetGroups(ctx, &rds.DescribeDBSubnetGroupsInput{DBSubnetGroupName: aws.String(r["group"])})),
		seen(obs, "params")(c.DescribeDBParameters(ctx, &rds.DescribeDBParametersInput{
			DBParameterGroupName: aws.String(r["params"]), Source: aws.String("user"),
		})),
		seen(obs, "snapshot")(c.DescribeDBSnapshots(ctx, &rds.DescribeDBSnapshotsInput{DBSnapshotIdentifier: aws.String(r["snapshot"])})),
	)
}

func cacheCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := elasticache.NewFromConfig(awsRowConfig(e))
	group := aws.String("rt-cache-params")

	if _, err := c.CreateCacheParameterGroup(ctx, &elasticache.CreateCacheParameterGroupInput{
		CacheParameterGroupName: group, CacheParameterGroupFamily: aws.String("redis7"), Description: aws.String("round trip params"),
	}); err != nil {
		return nil, err
	}

	if _, err := c.ModifyCacheParameterGroup(ctx, &elasticache.ModifyCacheParameterGroupInput{
		CacheParameterGroupName: group,
		ParameterNameValues: []cachetypes.ParameterNameValue{
			{ParameterName: aws.String("maxmemory-policy"), ParameterValue: aws.String("allkeys-lru")},
		},
	}); err != nil {
		return nil, err
	}

	rg, err := c.CreateReplicationGroup(ctx, &elasticache.CreateReplicationGroupInput{
		ReplicationGroupId: aws.String("rt-cache"), ReplicationGroupDescription: aws.String("round trip group"),
		Engine: aws.String("redis"), EngineVersion: aws.String("7.1"), CacheNodeType: aws.String("cache.t3.small"),
		NumCacheClusters: aws.Int32(2), AutomaticFailoverEnabled: aws.Bool(true), MultiAZEnabled: aws.Bool(true),
		CacheParameterGroupName: group, Port: aws.Int32(6390), SnapshotRetentionLimit: aws.Int32(4),
		SnapshotWindow: aws.String("05:00-06:00"), TransitEncryptionEnabled: aws.Bool(true), AtRestEncryptionEnabled: aws.Bool(true),
		AuthToken: aws.String("rt-auth-token-0123456789"),
		Tags:      []cachetypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"id": "rt-cache", "group": "rt-cache-params", "arn": aws.ToString(rg.ReplicationGroup.ARN)}, nil
}

// cacheWant is what cacheCreate wrote, as cacheRead reports it.
func cacheWant() servetest.Observed {
	const group = "group.ReplicationGroups.0."

	return servetest.Observed{
		group + "Description":                       `"round trip group"`,
		group + "AuthTokenEnabled":                  `true`,
		group + "AutomaticFailover":                 `"enabled"`,
		group + "CacheNodeType":                     `"cache.t3.small"`,
		group + "MemberClusters.1":                  `"rt-cache-002"`,
		group + "MultiAZ":                           `"enabled"`,
		group + "SnapshotRetentionLimit":            `4`,
		group + "SnapshotWindow":                    `"05:00-06:00"`,
		group + "TransitEncryptionEnabled":          `true`,
		"params.CacheParameterGroups.0.Description": `"round trip params"`,
		"param.maxmemory-policy":                    "allkeys-lru",
		"member.CacheClusters.0.CacheParameterGroup.CacheParameterGroupName": `"rt-cache-params"`,
		"tags.TagList.0.Value": `"prod"`,
	}
}

func cacheRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := elasticache.NewFromConfig(awsRowConfig(e))
	group := aws.String(r["group"])
	obs := servetest.Observed{}

	if err := seen(obs, "group")(c.DescribeReplicationGroups(ctx, &elasticache.DescribeReplicationGroupsInput{
		ReplicationGroupId: aws.String(r["id"]),
	})); err != nil {
		return nil, notFound(err, "ReplicationGroupNotFoundFault")
	}

	params, err := c.DescribeCacheParameters(ctx, &elasticache.DescribeCacheParametersInput{CacheParameterGroupName: group})
	if err != nil {
		return nil, err
	}

	for _, p := range params.Parameters {
		obs["param."+aws.ToString(p.ParameterName)] = aws.ToString(p.ParameterValue)
	}

	return obs, errors.Join(
		seen(obs, "params")(c.DescribeCacheParameterGroups(ctx, &elasticache.DescribeCacheParameterGroupsInput{
			CacheParameterGroupName: group,
		})),
		seen(obs, "member")(c.DescribeCacheClusters(ctx, &elasticache.DescribeCacheClustersInput{
			CacheClusterId: aws.String(r["id"] + "-001"), ShowCacheNodeInfo: aws.Bool(true),
		})),
		seen(obs, "tags")(c.ListTagsForResource(ctx, &elasticache.ListTagsForResourceInput{ResourceName: aws.String(r["arn"])})),
	)
}

func memorydbCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := memorydb.NewFromConfig(awsRowConfig(e))

	if _, err := c.CreateUser(ctx, &memorydb.CreateUserInput{
		UserName: aws.String("rt-user"), AccessString: aws.String("on ~app:* +@read"),
		AuthenticationMode: &memorydbtypes.AuthenticationMode{
			Type: memorydbtypes.InputAuthenticationTypePassword, Passwords: []string{"a-long-enough-password-1"},
		},
	}); err != nil {
		return nil, err
	}

	if _, err := c.CreateACL(ctx, &memorydb.CreateACLInput{ACLName: aws.String("rt-acl"), UserNames: []string{"rt-user"}}); err != nil {
		return nil, err
	}

	out, err := c.CreateCluster(ctx, &memorydb.CreateClusterInput{
		ClusterName: aws.String("rt-memorydb"), NodeType: aws.String("db.r6g.large"), ACLName: aws.String("rt-acl"),
		Description: aws.String("round trip cluster"), NumShards: aws.Int32(2), NumReplicasPerShard: aws.Int32(1),
		Port: aws.Int32(6391), SnapshotRetentionLimit: aws.Int32(3), MaintenanceWindow: aws.String("sun:05:00-sun:06:00"),
		Tags: []memorydbtypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"cluster": "rt-memorydb", "acl": "rt-acl", "user": "rt-user", "arn": aws.ToString(out.Cluster.ARN)}, nil
}

// memorydbWant is what memorydbCreate wrote, as memorydbRead reports it.
func memorydbWant() servetest.Observed {
	const cluster = "cluster.Clusters.0."

	return servetest.Observed{
		cluster + "ACLName":                         `"rt-acl"`,
		cluster + "ClusterEndpoint.Port":            `6391`,
		cluster + "Description":                     `"round trip cluster"`,
		cluster + "MaintenanceWindow":               `"sun:05:00-sun:06:00"`,
		cluster + "NumberOfShards":                  `2`,
		cluster + "SnapshotRetentionLimit":          `3`,
		"acl.ACLs.0.UserNames.0":                    `"rt-user"`,
		"user.Users.0.AccessString":                 `"on ~app:* +@read"`,
		"user.Users.0.Authentication.PasswordCount": `1`,
		"tags.TagList.0.Value":                      `"prod"`,
	}
}

func memorydbRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := memorydb.NewFromConfig(awsRowConfig(e))
	obs := servetest.Observed{}

	if err := seen(obs, "cluster")(c.DescribeClusters(ctx, &memorydb.DescribeClustersInput{
		ClusterName: aws.String(r["cluster"]), ShowShardDetails: aws.Bool(true),
	})); err != nil {
		return nil, notFound(err, "ClusterNotFoundFault")
	}

	return obs, errors.Join(
		seen(obs, "acl")(c.DescribeACLs(ctx, &memorydb.DescribeACLsInput{ACLName: aws.String(r["acl"])})),
		seen(obs, "user")(c.DescribeUsers(ctx, &memorydb.DescribeUsersInput{UserName: aws.String(r["user"])})),
		seen(obs, "tags")(c.ListTags(ctx, &memorydb.ListTagsInput{ResourceArn: aws.String(r["arn"])})),
	)
}

func keyspacesCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := keyspaces.NewFromConfig(awsRowConfig(e))
	space := aws.String("rt_keyspace")

	if _, err := c.CreateKeyspace(ctx, &keyspaces.CreateKeyspaceInput{
		KeyspaceName: space, Tags: []keyspacestypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	}); err != nil {
		return nil, err
	}

	out, err := c.CreateTable(ctx, &keyspaces.CreateTableInput{
		KeyspaceName: space, TableName: aws.String("rt_events"), Comment: &keyspacestypes.Comment{Message: aws.String("round trip events")},
		SchemaDefinition: &keyspacestypes.SchemaDefinition{
			AllColumns: []keyspacestypes.ColumnDefinition{
				{Name: aws.String("id"), Type: aws.String("uuid")}, {Name: aws.String("at"), Type: aws.String("timestamp")},
				{Name: aws.String("body"), Type: aws.String("text")},
			},
			PartitionKeys:  []keyspacestypes.PartitionKey{{Name: aws.String("id")}},
			ClusteringKeys: []keyspacestypes.ClusteringKey{{Name: aws.String("at"), OrderBy: keyspacestypes.SortOrderDesc}},
		},
		CapacitySpecification: &keyspacestypes.CapacitySpecification{
			ThroughputMode: keyspacestypes.ThroughputModeProvisioned, ReadCapacityUnits: aws.Int64(11), WriteCapacityUnits: aws.Int64(7),
		},
		PointInTimeRecovery: &keyspacestypes.PointInTimeRecovery{Status: keyspacestypes.PointInTimeRecoveryStatusEnabled},
		Ttl:                 &keyspacestypes.TimeToLive{Status: keyspacestypes.TimeToLiveStatusEnabled},
		DefaultTimeToLive:   aws.Int32(86400),
		Tags:                []keyspacestypes.Tag{{Key: aws.String("team"), Value: aws.String("data")}},
	})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"keyspace": "rt_keyspace", "table": "rt_events", "arn": aws.ToString(out.ResourceArn)}, nil
}

// keyspacesWant is what keyspacesCreate wrote, as keyspacesRead reports it.
func keyspacesWant() servetest.Observed {
	return servetest.Observed{
		"keyspace.KeyspaceName":                           `"rt_keyspace"`,
		"table.Comment.Message":                           `"round trip events"`,
		"table.CapacitySpecification.ReadCapacityUnits":   `11`,
		"table.DefaultTimeToLive":                         `86400`,
		"table.PointInTimeRecovery.Status":                `"ENABLED"`,
		"table.SchemaDefinition.AllColumns.2.Name":        `"body"`,
		"table.SchemaDefinition.ClusteringKeys.0.OrderBy": `"DESC"`,
		"table.Ttl.Status":                                `"ENABLED"`,
		"tags.Tags.0.Value":                               `"data"`,
	}
}

func keyspacesRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := keyspaces.NewFromConfig(awsRowConfig(e))
	space := aws.String(r["keyspace"])
	obs := servetest.Observed{}

	if err := seen(obs, "keyspace")(c.GetKeyspace(ctx, &keyspaces.GetKeyspaceInput{KeyspaceName: space})); err != nil {
		return nil, notFound(err, "ResourceNotFoundException")
	}

	return obs, errors.Join(
		seen(obs, "table")(c.GetTable(ctx, &keyspaces.GetTableInput{KeyspaceName: space, TableName: aws.String(r["table"])})),
		seen(obs, "tags")(c.ListTagsForResource(ctx, &keyspaces.ListTagsForResourceInput{ResourceArn: aws.String(r["arn"])})),
	)
}

func timestreamCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := timestreamwrite.NewFromConfig(awsRowConfig(e))
	database := aws.String("rt-timestream")

	if _, err := c.CreateDatabase(ctx, &timestreamwrite.CreateDatabaseInput{
		DatabaseName: database, KmsKeyId: aws.String(awsRowKMSKey),
		Tags: []timestreamtypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	}); err != nil {
		return nil, err
	}

	out, err := c.CreateTable(ctx, &timestreamwrite.CreateTableInput{
		DatabaseName: database, TableName: aws.String("rt-metrics"),
		RetentionProperties: &timestreamtypes.RetentionProperties{
			MemoryStoreRetentionPeriodInHours: aws.Int64(24), MagneticStoreRetentionPeriodInDays: aws.Int64(73),
		},
		MagneticStoreWriteProperties: &timestreamtypes.MagneticStoreWriteProperties{
			EnableMagneticStoreWrites: aws.Bool(true),
			MagneticStoreRejectedDataLocation: &timestreamtypes.MagneticStoreRejectedDataLocation{
				S3Configuration: &timestreamtypes.S3Configuration{
					BucketName: aws.String("rt-rejected"), ObjectKeyPrefix: aws.String("ts/"),
					EncryptionOption: timestreamtypes.S3EncryptionOptionSseS3,
				},
			},
		},
		Tags: []timestreamtypes.Tag{{Key: aws.String("team"), Value: aws.String("metrics")}},
	})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"database": "rt-timestream", "table": "rt-metrics", "arn": aws.ToString(out.Table.Arn)}, nil
}

// timestreamWant is what timestreamCreate wrote, as timestreamRead reports it.
func timestreamWant() servetest.Observed {
	const store = "table.Table.MagneticStoreWriteProperties."

	return servetest.Observed{
		"database.Database.KmsKeyId":                                           `"` + awsRowKMSKey + `"`,
		"database.Database.TableCount":                                         `1`,
		"table.Table.RetentionProperties.MemoryStoreRetentionPeriodInHours":    `24`,
		"table.Table.RetentionProperties.MagneticStoreRetentionPeriodInDays":   `73`,
		store + "EnableMagneticStoreWrites":                                    `true`,
		store + "MagneticStoreRejectedDataLocation.S3Configuration.BucketName": `"rt-rejected"`,

		"tags.Tags.0.Value": `"metrics"`,
	}
}

func timestreamRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := timestreamwrite.NewFromConfig(awsRowConfig(e))
	database := aws.String(r["database"])
	obs := servetest.Observed{}

	if err := seen(obs, "database")(c.DescribeDatabase(ctx, &timestreamwrite.DescribeDatabaseInput{DatabaseName: database})); err != nil {
		return nil, notFound(err, "ResourceNotFoundException")
	}

	return obs, errors.Join(
		seen(obs, "table")(c.DescribeTable(ctx, &timestreamwrite.DescribeTableInput{
			DatabaseName: database, TableName: aws.String(r["table"]),
		})),
		seen(obs, "tags")(c.ListTagsForResource(ctx, &timestreamwrite.ListTagsForResourceInput{ResourceARN: aws.String(r["arn"])})),
	)
}

func opensearchCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	out, err := opensearch.NewFromConfig(awsRowConfig(e)).CreateDomain(ctx, &opensearch.CreateDomainInput{
		DomainName: aws.String("rt-search"), EngineVersion: aws.String("OpenSearch_2.11"),
		ClusterConfig: &opensearchtypes.ClusterConfig{
			InstanceType: opensearchtypes.OpenSearchPartitionInstanceTypeT3SmallSearch, InstanceCount: aws.Int32(2),
			ZoneAwarenessEnabled: aws.Bool(true),
			ZoneAwarenessConfig:  &opensearchtypes.ZoneAwarenessConfig{AvailabilityZoneCount: aws.Int32(2)},
		},
		EBSOptions: &opensearchtypes.EBSOptions{
			EBSEnabled: aws.Bool(true), VolumeType: opensearchtypes.VolumeTypeGp3, VolumeSize: aws.Int32(30),
		},
		EncryptionAtRestOptions:     &opensearchtypes.EncryptionAtRestOptions{Enabled: aws.Bool(true)},
		NodeToNodeEncryptionOptions: &opensearchtypes.NodeToNodeEncryptionOptions{Enabled: aws.Bool(true)},
		DomainEndpointOptions: &opensearchtypes.DomainEndpointOptions{
			EnforceHTTPS: aws.Bool(true), TLSSecurityPolicy: opensearchtypes.TLSSecurityPolicyPolicyMinTls12201907,
		},
		AdvancedOptions: map[string]string{"rest.action.multi.allow_explicit_index": "false"},
		TagList:         []opensearchtypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"domain": "rt-search", "arn": aws.ToString(out.DomainStatus.ARN)}, nil
}

// opensearchWant is what opensearchCreate wrote, as opensearchRead reports it.
func opensearchWant() servetest.Observed {
	const status = "domain.DomainStatus."

	return servetest.Observed{
		status + "EngineVersion":                                           `"OpenSearch_2.11"`,
		status + "ClusterConfig.InstanceCount":                             `2`,
		status + "ClusterConfig.ZoneAwarenessConfig.AvailabilityZoneCount": `2`,
		status + "EBSOptions.VolumeSize":                                   `30`,
		status + "EncryptionAtRestOptions.Enabled":                         `true`,
		status + "DomainEndpointOptions.EnforceHTTPS":                      `true`,
		status + "DomainEndpointOptions.TLSSecurityPolicy":                 `"Policy-Min-TLS-1-2-2019-07"`,
		status + "AdvancedOptions.rest.action.multi.allow_explicit_index":  `"false"`,
		"config.DomainConfig.EBSOptions.Options.VolumeSize":                `30`,
		"tags.TagList.0.Value":                                             `"prod"`,
	}
}

func opensearchRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := opensearch.NewFromConfig(awsRowConfig(e))
	domain := aws.String(r["domain"])
	obs := servetest.Observed{}

	if err := seen(obs, "domain")(c.DescribeDomain(ctx, &opensearch.DescribeDomainInput{DomainName: domain})); err != nil {
		return nil, notFound(err, "ResourceNotFoundException")
	}

	return obs, errors.Join(
		seen(obs, "config")(c.DescribeDomainConfig(ctx, &opensearch.DescribeDomainConfigInput{DomainName: domain})),
		seen(obs, "tags")(c.ListTags(ctx, &opensearch.ListTagsInput{ARN: aws.String(r["arn"])})),
	)
}

const (
	aossRowEncryption = `{"Rules":[{"ResourceType":"collection","Resource":["collection/rt-collection"]}],"AWSOwnedKey":true}`
	aossRowAccess     = `[{"Rules":[{"ResourceType":"index","Resource":["index/rt-collection/*"],"Permission":["aoss:ReadDocument"]}],` +
		`"Principal":["arn:aws:iam::000000000000:role/rt-reader"]}]`
)

func aossCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := opensearchserverless.NewFromConfig(awsRowConfig(e))

	if _, err := c.CreateSecurityPolicy(ctx, &opensearchserverless.CreateSecurityPolicyInput{
		Name: aws.String("rt-encryption"), Type: aosstypes.SecurityPolicyTypeEncryption,
		Description: aws.String("round trip policy"), Policy: aws.String(aossRowEncryption),
	}); err != nil {
		return nil, err
	}

	if _, err := c.CreateAccessPolicy(ctx, &opensearchserverless.CreateAccessPolicyInput{
		Name: aws.String("rt-access"), Type: aosstypes.AccessPolicyTypeData, Policy: aws.String(aossRowAccess),
	}); err != nil {
		return nil, err
	}

	out, err := c.CreateCollection(ctx, &opensearchserverless.CreateCollectionInput{
		Name: aws.String("rt-collection"), Type: aosstypes.CollectionTypeTimeseries, Description: aws.String("round trip collection"),
		StandbyReplicas: aosstypes.StandbyReplicasDisabled,
		Tags:            []aosstypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"id": aws.ToString(out.CreateCollectionDetail.Id), "arn": aws.ToString(out.CreateCollectionDetail.Arn)}, nil
}

// aossWant is what aossCreate wrote, as aossRead reports it.
func aossWant() servetest.Observed {
	const collection = "collection.CollectionDetails.0."

	return servetest.Observed{
		collection + "Name":                         `"rt-collection"`,
		collection + "Type":                         `"TIMESERIES"`,
		collection + "Description":                  `"round trip collection"`,
		collection + "StandbyReplicas":              `"DISABLED"`,
		"security.SecurityPolicyDetail.Description": `"round trip policy"`,
		"access.AccessPolicyDetail.Name":            `"rt-access"`,
		"tags.Tags.0.Value":                         `"prod"`,
	}
}

func aossRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := opensearchserverless.NewFromConfig(awsRowConfig(e))

	got, err := c.BatchGetCollection(ctx, &opensearchserverless.BatchGetCollectionInput{Ids: []string{r["id"]}})
	if err != nil {
		return nil, err
	}

	// An unknown id comes back in CollectionErrorDetails, not as an error.
	if len(got.CollectionDetails) == 0 {
		return nil, fmt.Errorf("%w: collection %s", servetest.ErrNotFound, r["id"])
	}

	obs := servetest.Observed{}

	return obs, errors.Join(
		observe(obs, "collection", got, "ResultMetadata"),
		seen(obs, "security")(c.GetSecurityPolicy(ctx, &opensearchserverless.GetSecurityPolicyInput{
			Name: aws.String("rt-encryption"), Type: aosstypes.SecurityPolicyTypeEncryption,
		})),
		seen(obs, "access")(c.GetAccessPolicy(ctx, &opensearchserverless.GetAccessPolicyInput{
			Name: aws.String("rt-access"), Type: aosstypes.AccessPolicyTypeData,
		})),
		seen(obs, "tags")(c.ListTagsForResource(ctx, &opensearchserverless.ListTagsForResourceInput{ResourceArn: aws.String(r["arn"])})),
	)
}

const efsRowPolicy = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"*"},` +
	`"Action":"elasticfilesystem:ClientMount"}]}`

func efsCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := efs.NewFromConfig(awsRowConfig(e))

	_, subnets, err := awsRowNetwork(ctx, e, "10.42")
	if err != nil {
		return nil, err
	}

	fs, err := c.CreateFileSystem(ctx, &efs.CreateFileSystemInput{
		CreationToken: aws.String("rt-efs"), Encrypted: aws.Bool(true), PerformanceMode: efstypes.PerformanceModeGeneralPurpose,
		ThroughputMode: efstypes.ThroughputModeProvisioned, ProvisionedThroughputInMibps: aws.Float64(64),
		Tags: []efstypes.Tag{{Key: aws.String("Name"), Value: aws.String("rt-fs")}},
	})
	if err != nil {
		return nil, err
	}

	id := fs.FileSystemId

	if _, err := c.PutLifecycleConfiguration(ctx, &efs.PutLifecycleConfigurationInput{
		FileSystemId: id, LifecyclePolicies: []efstypes.LifecyclePolicy{{TransitionToIA: efstypes.TransitionToIARulesAfter30Days}},
	}); err != nil {
		return nil, err
	}

	if _, err := c.PutFileSystemPolicy(ctx, &efs.PutFileSystemPolicyInput{FileSystemId: id, Policy: aws.String(efsRowPolicy)}); err != nil {
		return nil, err
	}

	if _, err := c.CreateMountTarget(ctx, &efs.CreateMountTargetInput{
		FileSystemId: id, SubnetId: aws.String(subnets[0]), IpAddress: aws.String("10.42.1.25"),
	}); err != nil {
		return nil, err
	}

	if _, err := c.CreateAccessPoint(ctx, &efs.CreateAccessPointInput{
		ClientToken: aws.String("rt-access-point"), FileSystemId: id,
		PosixUser: &efstypes.PosixUser{Uid: aws.Int64(1001), Gid: aws.Int64(1002)},
		RootDirectory: &efstypes.RootDirectory{
			Path:         aws.String("/app"),
			CreationInfo: &efstypes.CreationInfo{OwnerUid: aws.Int64(1001), OwnerGid: aws.Int64(1002), Permissions: aws.String("0750")},
		},
		Tags: []efstypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	}); err != nil {
		return nil, err
	}

	return servetest.Ref{"id": aws.ToString(id)}, nil
}

// efsWant is what efsCreate wrote, as efsRead reports it.
func efsWant() servetest.Observed {
	const point = "points.AccessPoints.0."

	return servetest.Observed{
		"fs.FileSystems.0.CreationToken":                 `"rt-efs"`,
		"fs.FileSystems.0.Encrypted":                     `true`,
		"fs.FileSystems.0.ProvisionedThroughputInMibps":  `64`,
		"fs.FileSystems.0.Tags.0.Value":                  `"rt-fs"`,
		"targets.MountTargets.0.IpAddress":               `"10.42.1.25"`,
		point + "PosixUser.Uid":                          `1001`,
		point + "RootDirectory.CreationInfo.Permissions": `"0750"`,
		point + "Tags.0.Value":                           `"prod"`,
		"lifecycle.LifecyclePolicies.0.TransitionToIA":   `"AFTER_30_DAYS"`,
	}
}

func efsRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := efs.NewFromConfig(awsRowConfig(e))
	id := aws.String(r["id"])
	obs := servetest.Observed{}

	if err := seen(obs, "fs")(c.DescribeFileSystems(ctx, &efs.DescribeFileSystemsInput{FileSystemId: id})); err != nil {
		return nil, notFound(err, "FileSystemNotFound")
	}

	return obs, errors.Join(
		seen(obs, "targets")(c.DescribeMountTargets(ctx, &efs.DescribeMountTargetsInput{FileSystemId: id})),
		seen(obs, "points")(c.DescribeAccessPoints(ctx, &efs.DescribeAccessPointsInput{FileSystemId: id})),
		seen(obs, "lifecycle")(c.DescribeLifecycleConfiguration(ctx, &efs.DescribeLifecycleConfigurationInput{FileSystemId: id})),
		seen(obs, "policy")(c.DescribeFileSystemPolicy(ctx, &efs.DescribeFileSystemPolicyInput{FileSystemId: id})),
	)
}
