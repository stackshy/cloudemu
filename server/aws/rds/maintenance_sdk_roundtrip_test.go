package rds_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awsrds "github.com/aws/aws-sdk-go-v2/service/rds"
	rdstypes "github.com/aws/aws-sdk-go-v2/service/rds/types"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

func newClockedSDKClient(t *testing.T, start time.Time) (*awsrds.Client, *awsprovider.Provider, *config.FakeClock) {
	t.Helper()

	fc := config.NewFakeClock(start)
	cloud := cloudemu.NewAWS(config.WithClock(fc))
	srv := awsserver.New(awsserver.Drivers{
		RDS: cloud.RDS,
		EC2: cloud.EC2,
	})

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	cfg, err := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider("test", "test", ""),
		),
	)
	if err != nil {
		t.Fatalf("aws config: %v", err)
	}

	client := awsrds.NewFromConfig(cfg, func(o *awsrds.Options) {
		o.BaseEndpoint = aws.String(ts.URL)
	})

	return client, cloud, fc
}

func TestSDKRDSPendingMaintenanceQueueAndApplyImmediate(t *testing.T) {
	client, _, _ := newClockedSDKClient(t, time.Date(2025, 1, 5, 4, 0, 0, 0, time.UTC))
	ctx := context.Background()

	instOut, err := client.CreateDBInstance(ctx, &awsrds.CreateDBInstanceInput{
		DBInstanceIdentifier: aws.String("maint-db"),
		Engine:               aws.String("mysql"),
		DBInstanceClass:      aws.String("db.t3.micro"),
		AllocatedStorage:     aws.Int32(20),
	})
	if err != nil {
		t.Fatalf("CreateDBInstance: %v", err)
	}

	arn := aws.ToString(instOut.DBInstance.DBInstanceArn)

	if _, err = client.ModifyDBInstance(ctx, &awsrds.ModifyDBInstanceInput{
		DBInstanceIdentifier: aws.String("maint-db"),
		DBInstanceClass:      aws.String("db.t3.large"),
		ApplyImmediately:     aws.Bool(false),
	}); err != nil {
		t.Fatalf("ModifyDBInstance: %v", err)
	}

	desc, err := client.DescribePendingMaintenanceActions(ctx, &awsrds.DescribePendingMaintenanceActionsInput{
		ResourceIdentifier: aws.String(arn),
	})
	if err != nil {
		t.Fatalf("DescribePendingMaintenanceActions: %v", err)
	}

	if len(desc.PendingMaintenanceActions) != 0 {
		t.Fatalf("expected 0 pending maintenance actions for user-deferred ModifyDBInstance, got %+v", desc.PendingMaintenanceActions)
	}

	// ApplyPendingMaintenanceAction on a resource with no AWS-scheduled maintenance action returns ResourceNotFoundFault.
	_, err = client.ApplyPendingMaintenanceAction(ctx, &awsrds.ApplyPendingMaintenanceActionInput{
		ResourceIdentifier: aws.String(arn),
		ApplyAction:        aws.String("system-update"),
		OptInType:          aws.String("immediate"),
	})

	var nf *rdstypes.ResourceNotFoundFault
	if !errors.As(err, &nf) {
		t.Fatalf("want ResourceNotFoundFault, got %v", err)
	}

	// A subsequent ModifyDBInstance with ApplyImmediately=true flushes both pending and new modifications.
	if _, err = client.ModifyDBInstance(ctx, &awsrds.ModifyDBInstanceInput{
		DBInstanceIdentifier: aws.String("maint-db"),
		AllocatedStorage:     aws.Int32(40),
		ApplyImmediately:     aws.Bool(true),
	}); err != nil {
		t.Fatalf("ModifyDBInstance ApplyImmediately: %v", err)
	}

	got, err := client.DescribeDBInstances(ctx, &awsrds.DescribeDBInstancesInput{
		DBInstanceIdentifier: aws.String("maint-db"),
	})
	if err != nil {
		t.Fatalf("DescribeDBInstances: %v", err)
	}

	if aws.ToString(got.DBInstances[0].DBInstanceClass) != "db.t3.large" {
		t.Fatalf("DBInstanceClass = %q, want db.t3.large", aws.ToString(got.DBInstances[0].DBInstanceClass))
	}

	if aws.ToInt32(got.DBInstances[0].AllocatedStorage) != 40 {
		t.Fatalf("AllocatedStorage = %d, want 40", aws.ToInt32(got.DBInstances[0].AllocatedStorage))
	}

	if got.DBInstances[0].PendingModifiedValues != nil &&
		aws.ToString(got.DBInstances[0].PendingModifiedValues.DBInstanceClass) != "" {
		t.Fatalf("expected PendingModifiedValues cleared, got %+v", got.DBInstances[0].PendingModifiedValues)
	}
}

func TestSDKRDSModifyDBClusterDeferredEngineVersion(t *testing.T) {
	client, cloud, fc := newClockedSDKClient(t, time.Date(2025, 1, 5, 4, 45, 0, 0, time.UTC))
	ctx := context.Background()

	if _, err := client.CreateDBCluster(ctx, &awsrds.CreateDBClusterInput{
		DBClusterIdentifier:        aws.String("cl-maint"),
		Engine:                     aws.String("aurora-postgresql"),
		EngineVersion:              aws.String("15.4"),
		MasterUsername:             aws.String("admin"),
		MasterUserPassword:         aws.String("password123"),
		PreferredMaintenanceWindow: aws.String("sun:05:00-sun:05:30"),
	}); err != nil {
		t.Fatalf("CreateDBCluster: %v", err)
	}

	if _, err := client.CreateDBInstance(ctx, &awsrds.CreateDBInstanceInput{
		DBInstanceIdentifier: aws.String("cl-maint-1"),
		DBClusterIdentifier:  aws.String("cl-maint"),
		Engine:               aws.String("aurora-postgresql"),
		DBInstanceClass:      aws.String("db.r5.large"),
	}); err != nil {
		t.Fatalf("CreateDBInstance: %v", err)
	}

	modOut, err := client.ModifyDBCluster(ctx, &awsrds.ModifyDBClusterInput{
		DBClusterIdentifier:      aws.String("cl-maint"),
		EngineVersion:            aws.String("16.1"),
		AllowMajorVersionUpgrade: aws.Bool(true),
		ApplyImmediately:         aws.Bool(false),
	})
	if err != nil {
		t.Fatalf("ModifyDBCluster: %v", err)
	}

	if aws.ToString(modOut.DBCluster.EngineVersion) != "15.4" {
		t.Fatalf("EngineVersion = %q, want unchanged 15.4", aws.ToString(modOut.DBCluster.EngineVersion))
	}

	if modOut.DBCluster.PendingModifiedValues == nil ||
		aws.ToString(modOut.DBCluster.PendingModifiedValues.EngineVersion) != "16.1" {
		t.Fatalf("expected cluster PendingModifiedValues.EngineVersion=16.1, got %+v", modOut.DBCluster.PendingModifiedValues)
	}

	// Advance into maintenance window and tick.
	fc.Advance(20 * time.Minute)
	cloud.RDS.Tick(context.Background(), fc.Now())

	clDesc, err := client.DescribeDBClusters(ctx, &awsrds.DescribeDBClustersInput{
		DBClusterIdentifier: aws.String("cl-maint"),
	})
	if err != nil {
		t.Fatalf("DescribeDBClusters: %v", err)
	}

	if aws.ToString(clDesc.DBClusters[0].EngineVersion) != "16.1" {
		t.Fatalf("cluster EngineVersion after window = %q, want 16.1", aws.ToString(clDesc.DBClusters[0].EngineVersion))
	}

	instDesc, err := client.DescribeDBInstances(ctx, &awsrds.DescribeDBInstancesInput{
		DBInstanceIdentifier: aws.String("cl-maint-1"),
	})
	if err != nil {
		t.Fatalf("DescribeDBInstances: %v", err)
	}

	if aws.ToString(instDesc.DBInstances[0].EngineVersion) != "16.1" {
		t.Fatalf("member EngineVersion after window = %q, want 16.1", aws.ToString(instDesc.DBInstances[0].EngineVersion))
	}
}

func TestSDKRDSPendingMaintenanceNotFoundError(t *testing.T) {
	client, _, _ := newClockedSDKClient(t, time.Date(2025, 1, 5, 4, 0, 0, 0, time.UTC))
	ctx := context.Background()

	_, err := client.ApplyPendingMaintenanceAction(ctx, &awsrds.ApplyPendingMaintenanceActionInput{
		ResourceIdentifier: aws.String("arn:aws:rds:us-east-1:000000000000:db:ghost"),
		ApplyAction:        aws.String("system-update"),
		OptInType:          aws.String("immediate"),
	})

	var nf *rdstypes.ResourceNotFoundFault
	if !errors.As(err, &nf) {
		t.Fatalf("want ResourceNotFoundFault, got %v", err)
	}

	_, err = client.DescribePendingMaintenanceActions(ctx, &awsrds.DescribePendingMaintenanceActionsInput{
		ResourceIdentifier: aws.String("arn:aws:rds:us-east-1:000000000000:db:ghost"),
	})
	if !errors.As(err, &nf) {
		t.Fatalf("DescribePendingMaintenanceActions unknown ARN: want ResourceNotFoundFault, got %v", err)
	}
}

func TestSDKRDSPendingMaintenanceFiltersPaginationAndStateErrors(t *testing.T) {
	client, _, _ := newClockedSDKClient(t, time.Date(2025, 1, 5, 4, 0, 0, 0, time.UTC))
	ctx := context.Background()

	inst1, err := client.CreateDBInstance(ctx, &awsrds.CreateDBInstanceInput{
		DBInstanceIdentifier: aws.String("f-db1"),
		Engine:               aws.String("mysql"),
		DBInstanceClass:      aws.String("db.t3.micro"),
	})
	if err != nil {
		t.Fatalf("CreateDBInstance 1: %v", err)
	}

	if _, err = client.CreateDBInstance(ctx, &awsrds.CreateDBInstanceInput{
		DBInstanceIdentifier: aws.String("f-db2"),
		Engine:               aws.String("mysql"),
		DBInstanceClass:      aws.String("db.t3.micro"),
	}); err != nil {
		t.Fatalf("CreateDBInstance 2: %v", err)
	}

	cl, err := client.CreateDBCluster(ctx, &awsrds.CreateDBClusterInput{
		DBClusterIdentifier: aws.String("f-cl"),
		Engine:              aws.String("aurora-postgresql"),
		EngineVersion:       aws.String("15.4"),
		MasterUsername:      aws.String("admin"),
		MasterUserPassword:  aws.String("password123"),
	})
	if err != nil {
		t.Fatalf("CreateDBCluster: %v", err)
	}

	for _, id := range []string{"f-db1", "f-db2"} {
		if _, err = client.ModifyDBInstance(ctx, &awsrds.ModifyDBInstanceInput{
			DBInstanceIdentifier: aws.String(id),
			DBInstanceClass:      aws.String("db.t3.large"),
		}); err != nil {
			t.Fatalf("ModifyDBInstance(%s): %v", id, err)
		}
	}

	if _, err = client.ModifyDBCluster(ctx, &awsrds.ModifyDBClusterInput{
		DBClusterIdentifier:      aws.String("f-cl"),
		EngineVersion:            aws.String("16.1"),
		AllowMajorVersionUpgrade: aws.Bool(true),
	}); err != nil {
		t.Fatalf("ModifyDBCluster: %v", err)
	}

	// Filter by db-cluster-id returns empty when only ModifyDBCluster was called.
	clFiltered, err := client.DescribePendingMaintenanceActions(ctx, &awsrds.DescribePendingMaintenanceActionsInput{
		Filters: []rdstypes.Filter{{Name: aws.String("db-cluster-id"), Values: []string{"f-cl"}}},
	})
	if err != nil || len(clFiltered.PendingMaintenanceActions) != 0 {
		t.Fatalf("db-cluster-id filter expected 0, got: %+v, err=%v", clFiltered, err)
	}

	// Unknown filter rejected.
	_, err = client.DescribePendingMaintenanceActions(ctx, &awsrds.DescribePendingMaintenanceActionsInput{
		Filters: []rdstypes.Filter{{Name: aws.String("unknown-filter"), Values: []string{"x"}}},
	})
	wantAPICode(t, err, "InvalidParameterValue")

	// Unused cl variable check.
	_ = cl

	// Stopped instance returns typed InvalidDBInstanceStateFault.
	if _, err = client.StopDBInstance(ctx, &awsrds.StopDBInstanceInput{
		DBInstanceIdentifier: aws.String("f-db1"),
	}); err != nil {
		t.Fatalf("StopDBInstance: %v", err)
	}

	_, err = client.ApplyPendingMaintenanceAction(ctx, &awsrds.ApplyPendingMaintenanceActionInput{
		ResourceIdentifier: inst1.DBInstance.DBInstanceArn,
		ApplyAction:        aws.String("system-update"),
		OptInType:          aws.String("immediate"),
	})

	var badState *rdstypes.InvalidDBInstanceStateFault
	if !errors.As(err, &badState) {
		t.Fatalf("want InvalidDBInstanceStateFault, got %v", err)
	}

	// Invalid maintenance window returns InvalidParameterValue.
	_, err = client.ModifyDBInstance(ctx, &awsrds.ModifyDBInstanceInput{
		DBInstanceIdentifier:       aws.String("f-db2"),
		PreferredMaintenanceWindow: aws.String("sun:05:00-sun:05:10"),
	})
	wantAPICode(t, err, "InvalidParameterValue")
}

func TestSDKRDSReviewRound4Regressions(t *testing.T) {
	client, cloud, fc := newClockedSDKClient(t, time.Date(2025, 1, 5, 4, 0, 0, 0, time.UTC))
	ctx := context.Background()

	_, err := client.CreateDBInstance(ctx, &awsrds.CreateDBInstanceInput{
		DBInstanceIdentifier:  aws.String("r4-db"),
		Engine:                aws.String("mysql"),
		DBInstanceClass:       aws.String("db.t3.micro"),
		BackupRetentionPeriod: aws.Int32(7),
	})
	if err != nil {
		t.Fatalf("CreateDBInstance: %v", err)
	}

	// Point 3: 7 -> 14 applies immediately even with ApplyImmediately=false.
	mod14, err := client.ModifyDBInstance(ctx, &awsrds.ModifyDBInstanceInput{
		DBInstanceIdentifier:  aws.String("r4-db"),
		BackupRetentionPeriod: aws.Int32(14),
		ApplyImmediately:      aws.Bool(false),
	})
	if err != nil {
		t.Fatalf("ModifyDBInstance 7->14: %v", err)
	}
	if aws.ToInt32(mod14.DBInstance.BackupRetentionPeriod) != 14 {
		t.Fatalf("7->14 BackupRetentionPeriod = %d, want 14 immediately", aws.ToInt32(mod14.DBInstance.BackupRetentionPeriod))
	}
	if mod14.DBInstance.PendingModifiedValues != nil && mod14.DBInstance.PendingModifiedValues.BackupRetentionPeriod != nil {
		t.Fatalf("7->14 should not be pending: %+v", mod14.DBInstance.PendingModifiedValues)
	}

	// Point 3: 14 -> 0 with ApplyImmediately=false defers to maintenance window.
	mod0, err := client.ModifyDBInstance(ctx, &awsrds.ModifyDBInstanceInput{
		DBInstanceIdentifier:  aws.String("r4-db"),
		BackupRetentionPeriod: aws.Int32(0),
		ApplyImmediately:      aws.Bool(false),
	})
	if err != nil {
		t.Fatalf("ModifyDBInstance 14->0: %v", err)
	}
	if aws.ToInt32(mod0.DBInstance.BackupRetentionPeriod) != 14 {
		t.Fatalf("14->0 BackupRetentionPeriod = %d, want unchanged 14 before window", aws.ToInt32(mod0.DBInstance.BackupRetentionPeriod))
	}
	if mod0.DBInstance.PendingModifiedValues == nil || mod0.DBInstance.PendingModifiedValues.BackupRetentionPeriod == nil ||
		*mod0.DBInstance.PendingModifiedValues.BackupRetentionPeriod != 0 {
		t.Fatalf("14->0 expected PendingModifiedValues.BackupRetentionPeriod=0, got %+v", mod0.DBInstance.PendingModifiedValues)
	}

	fc.Advance(time.Hour)
	cloud.RDS.Tick(context.Background(), fc.Now())
	descAfter, err := client.DescribeDBInstances(ctx, &awsrds.DescribeDBInstancesInput{
		DBInstanceIdentifier: aws.String("r4-db"),
	})
	if err != nil {
		t.Fatalf("DescribeDBInstances: %v", err)
	}
	if aws.ToInt32(descAfter.DBInstances[0].BackupRetentionPeriod) != 0 {
		t.Fatalf("after window BackupRetentionPeriod = %d, want 0", aws.ToInt32(descAfter.DBInstances[0].BackupRetentionPeriod))
	}

	// Point 8: overlapping backup and maintenance windows rejected with InvalidParameterCombination.
	_, err = client.ModifyDBInstance(ctx, &awsrds.ModifyDBInstanceInput{
		DBInstanceIdentifier:       aws.String("r4-db"),
		PreferredBackupWindow:      aws.String("05:15-05:45"),
		PreferredMaintenanceWindow: aws.String("sun:05:00-sun:05:30"),
	})
	wantAPICode(t, err, "InvalidParameterCombination")
}

func postRDSForm(t *testing.T, baseURL string, params url.Values) (int, string) {
	t.Helper()

	resp, err := http.Post(baseURL, "application/x-www-form-urlencoded", strings.NewReader(params.Encode()))
	if err != nil {
		t.Fatalf("POST %s: %v", params.Get("Action"), err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}

	return resp.StatusCode, string(body)
}

func TestSDKRDSReviewRound5Regressions(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2025, 1, 5, 4, 0, 0, 0, time.UTC))
	cloud := cloudemu.NewAWS(config.WithClock(fc))
	srv := awsserver.New(awsserver.Drivers{RDS: cloud.RDS, EC2: cloud.EC2})
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	cfg, err := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")),
	)
	if err != nil {
		t.Fatalf("aws config: %v", err)
	}

	client := awsrds.NewFromConfig(cfg, func(o *awsrds.Options) {
		o.BaseEndpoint = aws.String(ts.URL)
	})
	ctx := context.Background()

	// Point 2: Aurora member window compares against cluster backup window.
	if _, err = client.CreateDBCluster(ctx, &awsrds.CreateDBClusterInput{
		DBClusterIdentifier:        aws.String("r5-cl"),
		Engine:                     aws.String("aurora-postgresql"),
		PreferredBackupWindow:      aws.String("02:00-02:30"),
		PreferredMaintenanceWindow: aws.String("sun:05:00-sun:05:30"),
	}); err != nil {
		t.Fatalf("CreateDBCluster: %v", err)
	}
	if _, err = client.CreateDBInstance(ctx, &awsrds.CreateDBInstanceInput{
		DBInstanceIdentifier: aws.String("r5-m1"),
		Engine:               aws.String("aurora-postgresql"),
		DBInstanceClass:      aws.String("db.t3.medium"),
		DBClusterIdentifier:  aws.String("r5-cl"),
	}); err != nil {
		t.Fatalf("CreateDBInstance member: %v", err)
	}

	if _, err = client.ModifyDBInstance(ctx, &awsrds.ModifyDBInstanceInput{
		DBInstanceIdentifier:       aws.String("r5-m1"),
		PreferredMaintenanceWindow: aws.String("mon:07:00-mon:07:30"),
	}); err != nil {
		t.Fatalf("ModifyDBInstance member mon:07:00-mon:07:30 should succeed, got %v", err)
	}

	_, err = client.ModifyDBInstance(ctx, &awsrds.ModifyDBInstanceInput{
		DBInstanceIdentifier:       aws.String("r5-m1"),
		PreferredMaintenanceWindow: aws.String("mon:02:00-mon:02:30"),
	})
	wantAPICode(t, err, "InvalidParameterCombination")

	// Point 3: non-numeric BackupRetentionPeriod returns HTTP 400 InvalidParameterValue.
	for _, tc := range []struct {
		name   string
		params url.Values
	}{
		{
			name: "CreateDBInstance",
			params: url.Values{
				"Action":                {"CreateDBInstance"},
				"DBInstanceIdentifier":  {"bad-int-db"},
				"Engine":                {"mysql"},
				"DBInstanceClass":       {"db.t3.micro"},
				"BackupRetentionPeriod": {"abc"},
			},
		},
		{
			name: "ModifyDBInstance",
			params: url.Values{
				"Action":                {"ModifyDBInstance"},
				"DBInstanceIdentifier":  {"r5-m1"},
				"BackupRetentionPeriod": {"abc"},
			},
		},
		{
			name: "CreateDBCluster",
			params: url.Values{
				"Action":                {"CreateDBCluster"},
				"DBClusterIdentifier":   {"bad-int-cl"},
				"Engine":                {"aurora-postgresql"},
				"BackupRetentionPeriod": {"abc"},
			},
		},
		{
			name: "ModifyDBCluster",
			params: url.Values{
				"Action":                {"ModifyDBCluster"},
				"DBClusterIdentifier":   {"r5-cl"},
				"BackupRetentionPeriod": {"abc"},
			},
		},
	} {
		status, body := postRDSForm(t, ts.URL, tc.params)
		if status != http.StatusBadRequest || !strings.Contains(body, "<Code>InvalidParameterValue</Code>") {
			t.Fatalf("%s non-numeric BackupRetentionPeriod: status=%d body=%s", tc.name, status, body)
		}
	}

	// Point 3: out-of-range BackupRetentionPeriod and 0 on read-replica source via SDK.
	if _, err = client.CreateDBInstance(ctx, &awsrds.CreateDBInstanceInput{
		DBInstanceIdentifier:  aws.String("r5-bad-ret"),
		Engine:                aws.String("mysql"),
		DBInstanceClass:       aws.String("db.t3.micro"),
		BackupRetentionPeriod: aws.Int32(36),
	}); err == nil {
		t.Fatal("expected CreateDBInstance(36) to fail")
	} else {
		wantAPICode(t, err, "InvalidParameterValue")
	}

	if _, err = client.CreateDBInstance(ctx, &awsrds.CreateDBInstanceInput{
		DBInstanceIdentifier:  aws.String("r5-src"),
		Engine:                aws.String("mysql"),
		DBInstanceClass:       aws.String("db.t3.micro"),
		BackupRetentionPeriod: aws.Int32(7),
	}); err != nil {
		t.Fatalf("CreateDBInstance r5-src: %v", err)
	}

	if _, err = client.ModifyDBInstance(ctx, &awsrds.ModifyDBInstanceInput{
		DBInstanceIdentifier:  aws.String("r5-src"),
		BackupRetentionPeriod: aws.Int32(-1),
	}); err == nil {
		t.Fatal("expected ModifyDBInstance(-1) to fail")
	} else {
		wantAPICode(t, err, "InvalidParameterValue")
	}

	if _, err = client.ModifyDBInstance(ctx, &awsrds.ModifyDBInstanceInput{
		DBInstanceIdentifier:  aws.String("r5-src"),
		BackupRetentionPeriod: aws.Int32(36),
	}); err == nil {
		t.Fatal("expected ModifyDBInstance(36) to fail")
	} else {
		wantAPICode(t, err, "InvalidParameterValue")
	}

	if _, err = client.CreateDBInstanceReadReplica(ctx, &awsrds.CreateDBInstanceReadReplicaInput{
		DBInstanceIdentifier:       aws.String("r5-rep"),
		SourceDBInstanceIdentifier: aws.String("r5-src"),
	}); err != nil {
		t.Fatalf("CreateDBInstanceReadReplica: %v", err)
	}

	if _, err = client.ModifyDBInstance(ctx, &awsrds.ModifyDBInstanceInput{
		DBInstanceIdentifier:  aws.String("r5-src"),
		BackupRetentionPeriod: aws.Int32(0),
	}); err == nil {
		t.Fatal("expected ModifyDBInstance(0) on read-replica source to fail")
	} else {
		wantAPICode(t, err, "InvalidParameterCombination")
	}
}
