package terraform_test

import (
	"bytes"
	"context"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hashicorp/terraform-exec/tfexec"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

const rdsMaintInitialTF = `terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 5.0"
    }
  }
}

variable "endpoint" {
  type = string
}

provider "aws" {
  access_key = "test"
  secret_key = "test"
  region     = "us-east-1"

  s3_use_path_style           = true
  skip_credentials_validation = true
  skip_metadata_api_check     = true
  skip_requesting_account_id  = true

  endpoints {
    rds = var.endpoint
    ec2 = var.endpoint
    iam = var.endpoint
    sts = var.endpoint
  }
}

resource "aws_db_instance" "db" {
  identifier                 = "tf-maint-db"
  engine                     = "mysql"
  engine_version             = "8.0.35"
  instance_class             = "db.t3.micro"
  allocated_storage          = 20
  username                   = "admin"
  password                   = "SuperSecret123!"
  skip_final_snapshot = true
  maintenance_window  = "sun:05:00-sun:05:30"
  apply_immediately   = false
}

resource "aws_rds_cluster" "cl" {
  cluster_identifier           = "tf-maint-cl"
  engine                       = "aurora-postgresql"
  engine_version               = "15.4"
  master_username              = "admin"
  master_password              = "SuperSecret123!"
  skip_final_snapshot          = true
  preferred_maintenance_window = "sun:05:00-sun:05:30"
  apply_immediately            = false
}
`

const rdsMaintUpdatedTF = `terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 5.0"
    }
  }
}

variable "endpoint" {
  type = string
}

provider "aws" {
  access_key = "test"
  secret_key = "test"
  region     = "us-east-1"

  s3_use_path_style           = true
  skip_credentials_validation = true
  skip_metadata_api_check     = true
  skip_requesting_account_id  = true

  endpoints {
    rds = var.endpoint
    ec2 = var.endpoint
    iam = var.endpoint
    sts = var.endpoint
  }
}

resource "aws_db_instance" "db" {
  identifier                 = "tf-maint-db"
  engine                     = "mysql"
  engine_version             = "8.0.35"
  instance_class             = "db.t3.large"
  allocated_storage          = 20
  username                   = "admin"
  password                   = "SuperSecret123!"
  skip_final_snapshot = true
  maintenance_window  = "sun:05:00-sun:05:30"
  apply_immediately   = false
}

resource "aws_rds_cluster" "cl" {
  cluster_identifier           = "tf-maint-cl"
  engine                       = "aurora-postgresql"
  engine_version               = "16.1"
  allow_major_version_upgrade  = true
  master_username              = "admin"
  master_password              = "SuperSecret123!"
  skip_final_snapshot          = true
  preferred_maintenance_window = "sun:05:00-sun:05:30"
  apply_immediately            = false
}
`

func TestTerraformRDSPendingMaintenanceWindowConverges(t *testing.T) {
	onTFLeg(t, legAWS)
	onTFHalf(t, t.Name())
	onTFBackend(t, backendInProcess)

	bin := tfBinary(t)
	fc := config.NewFakeClock(time.Date(2025, 1, 5, 4, 45, 0, 0, time.UTC))
	awsProv := cloudemu.NewAWS(config.WithClock(fc))
	srv := httptest.NewServer(awsserver.NewFromProvider(awsProv))
	defer srv.Close()

	t.Setenv("TF_PLUGIN_CACHE_DIR", pluginCacheDir(t))
	work := t.TempDir()
	mainTF := filepath.Join(work, "main.tf")
	require.NoError(t, os.WriteFile(mainTF, []byte(rdsMaintInitialTF), 0o600))

	tf, err := tfexec.NewTerraform(work, bin)
	require.NoError(t, err)

	ctx := context.Background()
	endpoint := tfexec.Var("endpoint=" + srv.URL)

	require.NoError(t, tf.Init(ctx), "terraform init")
	require.NoError(t, tf.Apply(ctx, endpoint), "initial terraform apply")
	t.Cleanup(func() { _ = tf.Destroy(context.Background(), endpoint) })

	// Update instance_class and cluster engine_version with apply_immediately=false.
	require.NoError(t, os.WriteFile(mainTF, []byte(rdsMaintUpdatedTF), 0o600))
	require.NoError(t, tf.Apply(ctx, endpoint), "deferred modify terraform apply")

	// Before the maintenance window: instance is still db.t3.micro and cluster is still 15.4,
	// so a plan reports pending drift for both resources.
	var prePlanOut bytes.Buffer
	tf.SetStdout(&prePlanOut)
	changedBefore, err := tf.Plan(ctx, endpoint)
	tf.SetStdout(io.Discard)
	require.NoError(t, err, "plan before window")
	assert.True(t, changedBefore, "expected plan before window to show pending diff")
	assert.Contains(t, prePlanOut.String(), "aws_db_instance.db")
	assert.Contains(t, prePlanOut.String(), "aws_rds_cluster.cl")

	// Advance FakeClock into the maintenance window (sun:05:00) and tick.
	fc.Advance(20 * time.Minute)
	require.True(t, awsProv.RDS.Tick(context.Background(), fc.Now()), "expected Tick in window to apply pending modifications")

	// After the maintenance window: plan must be completely empty.
	var planOut bytes.Buffer
	tf.SetStdout(&planOut)
	changedAfter, err := tf.Plan(ctx, endpoint)
	tf.SetStdout(io.Discard)
	require.NoError(t, err, "plan after window")

	if changedAfter {
		t.Logf("non-empty plan after maintenance window:\n%s", planOut.String())
	}

	assert.False(t, changedAfter, "plan after maintenance window must be empty")
	require.NoError(t, tf.Destroy(ctx, endpoint), "terraform destroy")
}
