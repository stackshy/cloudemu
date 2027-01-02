//go:build unix

package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	aiplatform "google.golang.org/api/aiplatform/v1"
	alloydb "google.golang.org/api/alloydb/v1"
	backupdr "google.golang.org/api/backupdr/v1"
	bigquery "google.golang.org/api/bigquery/v2"
	composer "google.golang.org/api/composer/v1"
	datacatalog "google.golang.org/api/datacatalog/v1"
	dataform "google.golang.org/api/dataform/v1beta1"
	datafusion "google.golang.org/api/datafusion/v1"
	dataplex "google.golang.org/api/dataplex/v1"
	dataproc "google.golang.org/api/dataproc/v1"
	"google.golang.org/api/googleapi"
	managedkafka "google.golang.org/api/managedkafka/v1"
	metastore "google.golang.org/api/metastore/v1"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// gcpDataRows are the state round-trip rows of the GCP data and analytics
// services. Where the handler does not serve a kind the plan names, the row
// uses what it serves: BigQuery has no streaming inserts, Dataproc no jobs,
// Dataform no workspaces and Backup and DR no backup plans.
func gcpDataRows() []servetest.Case {
	return []servetest.Case{
		{Name: "gcp/alloydb/cluster+instance+user+backup", Create: alloydbCreate, Read: alloydbRead, Want: alloydbWant()},
		{Name: "gcp/bigquery/dataset+table+view", Create: bigqueryCreate, Read: bigqueryRead, Want: bigqueryWant()},
		{Name: "gcp/composer/environment", Create: composerCreate, Read: composerRead, Want: composerWant()},
		{Name: "gcp/datacatalog/entry+tag+template", Create: datacatalogCreate, Read: datacatalogRead, Want: datacatalogWant()},
		{Name: "gcp/dataform/repository", Create: dataformCreate, Read: dataformRead, Want: dataformWant()},
		{Name: "gcp/datafusion/instance", Create: datafusionCreate, Read: datafusionRead, Want: datafusionWant()},
		{Name: "gcp/dataplex/lake+zone+asset", Create: dataplexCreate, Read: dataplexRead, Want: dataplexWant()},
		{Name: "gcp/dataproc/cluster+operation", Create: dataprocCreate, Read: dataprocRead, Want: dataprocWant()},
		{Name: "gcp/managedkafka/cluster+topic", Create: managedkafkaCreate, Read: managedkafkaRead, Want: managedkafkaWant()},
		{Name: "gcp/metastore/service", Create: metastoreCreate, Read: metastoreRead, Want: metastoreWant()},
		{Name: "gcp/backupdr/vault", Create: backupdrCreate, Read: backupdrRead, Want: backupdrWant()},
		{Name: "gcp/vertexai/dataset+model+endpoint", Create: vertexaiCreate, Read: vertexaiRead, Want: vertexaiWant()},
	}
}

// gcpLocation is the parent of every regional resource of the GCP rows.
const gcpLocation = "projects/" + gcpProject + "/locations/" + gcpRegion

var errPartlyGone = errors.New("some of the row's resources are gone and some are not")

// gcpClient builds a REST client on inst, for example with
// alloydb.NewService. suffix is the API's path prefix.
func gcpClient[T any](ctx context.Context, inst *servetest.Instance, suffix string,
	newService func(context.Context, ...option.ClientOption) (*T, error),
) (*T, error) {
	return newService(ctx, gcpOpts(inst, suffix)...)
}

// gcpSetup makes sure the project exists and returns a client to create in it.
func gcpSetup[T any](ctx context.Context, e *servetest.Env, suffix string,
	newService func(context.Context, ...option.ClientOption) (*T, error),
) (*T, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	return gcpClient(ctx, e.Inst, suffix, newService)
}

// gcpDo runs a write whose answer the row does not need. do is the Do method
// of a google.golang.org/api call.
func gcpDo[T any](do func(...googleapi.CallOption) (*T, error)) error {
	_, err := do()

	return err
}

// gcpReads collects the reads of one row.
type gcpReads struct {
	obs         servetest.Observed
	found, gone []string
	err         error
}

func newGCPReads() *gcpReads { return &gcpReads{obs: servetest.Observed{}} }

// gcpGet reads one resource of the row and observes it under name.
func gcpGet[T any](r *gcpReads, name string, do func(...googleapi.CallOption) (*T, error)) {
	if r.err != nil {
		return
	}

	v, err := do()

	switch err = notFound(err); {
	case errors.Is(err, servetest.ErrNotFound):
		r.gone = append(r.gone, name)
	case err != nil:
		r.err = fmt.Errorf("%s: %w", name, err)
	default:
		r.found = append(r.found, name)
		r.err = observe(r.obs, name, v)
	}
}

// gcpGetSet is gcpGet for a resource that answers 200 even when nobody wrote
// it, such as a list or a policy: it is gone once written reports false.
func gcpGetSet[T any](r *gcpReads, name string, do func(...googleapi.CallOption) (*T, error), written func(*T) bool) {
	gcpGet(r, name, func(opts ...googleapi.CallOption) (*T, error) {
		v, err := do(opts...)
		if err == nil && !written(v) {
			return nil, fmt.Errorf("%w: %s holds nothing the row wrote", servetest.ErrNotFound, name)
		}

		return v, err
	})
}

// result is the row's read. The row is not found once all its resources are;
// a mix is an error of its own, so neither a reset that keeps a child nor a
// restore that loses one passes.
func (r *gcpReads) result() (servetest.Observed, error) {
	switch {
	case r.err != nil:
		return nil, r.err
	case len(r.gone) == 0:
		return r.obs, nil
	case len(r.found) == 0:
		return nil, fmt.Errorf("%w: %s", servetest.ErrNotFound, strings.Join(r.gone, ", "))
	default:
		return nil, fmt.Errorf("%w: gone: %s; found: %s", errPartlyGone, strings.Join(r.gone, ", "), strings.Join(r.found, ", "))
	}
}

// responseName is the name of the resource in a finished operation's response.
func responseName(resp googleapi.RawMessage) (string, error) {
	obs, err := flatJSON(resp)
	if err != nil {
		return "", err
	}

	var name string
	err = unquote(obs["name"], &name)

	return name, err
}

func alloydbCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/", alloydb.NewService)
	if err != nil {
		return nil, err
	}

	cluster := gcpLocation + "/clusters/rt-alloydb"
	clusters := svc.Projects.Locations.Clusters

	return servetest.Ref{"cluster": cluster, "backup": gcpLocation + "/backups/rt-alloydb-backup"}, errors.Join(
		gcpDo(clusters.Create(gcpLocation, &alloydb.Cluster{
			DatabaseVersion: "POSTGRES_15", DisplayName: "rt cluster", Labels: map[string]string{"env": "prod"},
			NetworkConfig: &alloydb.NetworkConfig{Network: "projects/" + gcpProject + "/global/networks/default"},
			InitialUser:   &alloydb.UserPassword{User: "postgres", Password: "rt-password"},
			AutomatedBackupPolicy: &alloydb.AutomatedBackupPolicy{
				Enabled: true, BackupWindow: "1800s", Labels: map[string]string{"kind": "auto"},
				QuantityBasedRetention: &alloydb.QuantityBasedRetention{Count: 5},
				WeeklySchedule: &alloydb.WeeklySchedule{
					DaysOfWeek: []string{"MONDAY"}, StartTimes: []*alloydb.GoogleTypeTimeOfDay{{Hours: 23}},
				},
			},
		}).ClusterId("rt-alloydb").Context(ctx).Do),
		gcpDo(clusters.Instances.Create(cluster, &alloydb.Instance{
			InstanceType: "PRIMARY", AvailabilityType: "ZONAL", MachineConfig: &alloydb.MachineConfig{CpuCount: 4},
			GceZone: gcpZone, Labels: map[string]string{"role": "primary"}, DatabaseFlags: map[string]string{"max_connections": "500"},
		}).InstanceId("rt-primary").Context(ctx).Do),
		gcpDo(clusters.Users.Create(cluster, &alloydb.User{
			UserType: "ALLOYDB_BUILT_IN", Password: "rt-password", DatabaseRoles: []string{"alloydbsuperuser", "app"},
		}).UserId("rt-user").Context(ctx).Do),
		gcpDo(svc.Projects.Locations.Backups.Create(gcpLocation, &alloydb.Backup{
			ClusterName: cluster, Type: "ON_DEMAND", Labels: map[string]string{"env": "prod"},
			Description: "before the upgrade", DisplayName: "rt backup",
		}).BackupId("rt-alloydb-backup").Context(ctx).Do),
	)
}

// alloydbWant is what alloydbCreate wrote, as alloydbRead reports it.
func alloydbWant() servetest.Observed {
	return servetest.Observed{
		"backup.clusterName":                                              `"projects/cloudemu-local/locations/us-central1/clusters/rt-alloydb"`,
		"backup.description":                                              `"before the upgrade"`,
		"backup.displayName":                                              `"rt backup"`,
		"backup.labels.env":                                               `"prod"`,
		"backup.type":                                                     `"ON_DEMAND"`,
		"cluster.automatedBackupPolicy.backupWindow":                      `"1800s"`,
		"cluster.automatedBackupPolicy.enabled":                           "true",
		"cluster.automatedBackupPolicy.labels.kind":                       `"auto"`,
		"cluster.automatedBackupPolicy.quantityBasedRetention.count":      "5",
		"cluster.automatedBackupPolicy.weeklySchedule.daysOfWeek.0":       `"MONDAY"`,
		"cluster.automatedBackupPolicy.weeklySchedule.startTimes.0.hours": "23",
		"cluster.databaseVersion":                                         `"POSTGRES_15"`,
		"cluster.displayName":                                             `"rt cluster"`,
		"cluster.labels.env":                                              `"prod"`,
		"cluster.networkConfig.network":                                   `"projects/cloudemu-local/global/networks/default"`,
		"instance.databaseFlags.max_connections":                          `"500"`,
		"instance.gceZone":                                                `"us-central1-a"`,
		"instance.availabilityType":                                       `"ZONAL"`,
		"instance.instanceType":                                           `"PRIMARY"`,
		"instance.labels.role":                                            `"primary"`,
		"instance.machineConfig.cpuCount":                                 "4",
		"user.databaseRoles.1":                                            `"app"`,
		"user.userType":                                                   `"ALLOYDB_BUILT_IN"`,
	}
}

func alloydbRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/", alloydb.NewService)
	if err != nil {
		return nil, err
	}

	got, clusters := newGCPReads(), svc.Projects.Locations.Clusters
	gcpGet(got, "cluster", clusters.Get(r["cluster"]).Context(ctx).Do)
	gcpGet(got, "instance", clusters.Instances.Get(r["cluster"]+"/instances/rt-primary").Context(ctx).Do)
	gcpGet(got, "user", clusters.Users.Get(r["cluster"]+"/users/rt-user").Context(ctx).Do)
	gcpGet(got, "backup", svc.Projects.Locations.Backups.Get(r["backup"]).Context(ctx).Do)

	return got.result()
}

func bigqueryCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/bigquery/v2/", bigquery.NewService)
	if err != nil {
		return nil, err
	}

	const dataset = "rt_dataset"

	return servetest.Ref{"dataset": dataset}, errors.Join(
		gcpDo(svc.Datasets.Insert(gcpProject, &bigquery.Dataset{
			DatasetReference: &bigquery.DatasetReference{ProjectId: gcpProject, DatasetId: dataset},
			FriendlyName:     "rt", Description: "kept", Location: "EU", DefaultTableExpirationMs: 7200000,
			Labels: map[string]string{"env": "prod"},
			Access: []*bigquery.DatasetAccess{
				{Role: "OWNER", SpecialGroup: "projectOwners"}, {Role: "roles/bigquery.dataViewer", UserByEmail: "reader@example.com"},
			},
		}).Context(ctx).Do),
		gcpDo(svc.Tables.Insert(gcpProject, dataset, &bigquery.Table{
			TableReference: &bigquery.TableReference{ProjectId: gcpProject, DatasetId: dataset, TableId: "events"},
			Description:    "event log", Labels: map[string]string{"team": "events"},
			Schema: &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{
				{Name: "at", Type: "TIMESTAMP", Mode: "REQUIRED"},
				{Name: "payload", Type: "RECORD", Mode: "REPEATED", Fields: []*bigquery.TableFieldSchema{
					{Name: "key", Type: "STRING", Description: "payload key"},
				}},
			}},
			TimePartitioning: &bigquery.TimePartitioning{Type: "DAY", Field: "at", ExpirationMs: 86400000},
			Clustering:       &bigquery.Clustering{Fields: []string{"at"}},
		}).Context(ctx).Do),
		gcpDo(svc.Tables.Insert(gcpProject, dataset, &bigquery.Table{
			TableReference: &bigquery.TableReference{ProjectId: gcpProject, DatasetId: dataset, TableId: "recent"},
			View: &bigquery.ViewDefinition{
				Query: "SELECT at FROM rt_dataset.events", UseLegacySql: false, ForceSendFields: []string{"UseLegacySql"},
			},
		}).Context(ctx).Do),
	)
}

// bigqueryWant is what bigqueryCreate wrote, as bigqueryRead reports it.
func bigqueryWant() servetest.Observed {
	return servetest.Observed{
		"dataset.access.0.specialGroup":              `"projectOwners"`,
		"dataset.access.1.role":                      `"READER"`,
		"dataset.access.1.userByEmail":               `"reader@example.com"`,
		"dataset.defaultTableExpirationMs":           `"7200000"`,
		"dataset.description":                        `"kept"`,
		"dataset.friendlyName":                       `"rt"`,
		"dataset.labels.env":                         `"prod"`,
		"dataset.location":                           `"EU"`,
		"table.clustering.fields.0":                  `"at"`,
		"table.description":                          `"event log"`,
		"table.labels.team":                          `"events"`,
		"table.schema.fields.0.mode":                 `"REQUIRED"`,
		"table.schema.fields.0.type":                 `"TIMESTAMP"`,
		"table.schema.fields.1.fields.0.description": `"payload key"`,
		"table.schema.fields.1.mode":                 `"REPEATED"`,
		"table.timePartitioning.expirationMs":        `"86400000"`,
		"table.timePartitioning.field":               `"at"`,
		"view.type":                                  `"VIEW"`,
		"view.view.query":                            `"SELECT at FROM rt_dataset.events"`,
	}
}

func bigqueryRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/bigquery/v2/", bigquery.NewService)
	if err != nil {
		return nil, err
	}

	got := newGCPReads()
	gcpGet(got, "dataset", svc.Datasets.Get(gcpProject, r["dataset"]).Context(ctx).Do)
	gcpGet(got, "table", svc.Tables.Get(gcpProject, r["dataset"], "events").Context(ctx).Do)
	gcpGet(got, "view", svc.Tables.Get(gcpProject, r["dataset"], "recent").Context(ctx).Do)

	return got.result()
}

func composerCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/", composer.NewService)
	if err != nil {
		return nil, err
	}

	name := gcpLocation + "/environments/rt-composer"

	envs := svc.Projects.Locations.Environments

	return servetest.Ref{"environment": name}, gcpDo(envs.Create(gcpLocation, &composer.Environment{
		Name: name, Labels: map[string]string{"env": "prod"},
		Config: &composer.EnvironmentConfig{
			EnvironmentSize: "ENVIRONMENT_SIZE_MEDIUM",
			SoftwareConfig: &composer.SoftwareConfig{
				ImageVersion: "composer-2.9.7-airflow-2.9.3", EnvVariables: map[string]string{"STAGE": "prod"},
				PypiPackages: map[string]string{"numpy": "==1.26.4"},
			},
			PrivateEnvironmentConfig: &composer.PrivateEnvironmentConfig{EnablePrivateEnvironment: true},
		},
	}).Context(ctx).Do)
}

// composerWant is what composerCreate wrote, as composerRead reports it.
func composerWant() servetest.Observed {
	return servetest.Observed{
		"environment.config.environmentSize":                                   `"ENVIRONMENT_SIZE_MEDIUM"`,
		"environment.config.privateEnvironmentConfig.enablePrivateEnvironment": "true",
		"environment.config.softwareConfig.envVariables.STAGE":                 `"prod"`,
		"environment.config.softwareConfig.imageVersion":                       `"composer-2.9.7-airflow-2.9.3"`,
		"environment.config.softwareConfig.pypiPackages.numpy":                 `"==1.26.4"`,
		"environment.labels.env":                                               `"prod"`,
		"environment.name":                                                     `"` + gcpLocation + `/environments/rt-composer"`,
	}
}

func composerRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/", composer.NewService)
	if err != nil {
		return nil, err
	}

	got := newGCPReads()
	gcpGet(got, "environment", svc.Projects.Locations.Environments.Get(r["environment"]).Context(ctx).Do)

	return got.result()
}

func datacatalogCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/", datacatalog.NewService)
	if err != nil {
		return nil, err
	}

	group, template := gcpLocation+"/entryGroups/rt_group", gcpLocation+"/tagTemplates/rt_template"
	entry := group + "/entries/rt_entry"
	groups := svc.Projects.Locations.EntryGroups

	if err := errors.Join(
		gcpDo(groups.Create(gcpLocation, &datacatalog.GoogleCloudDatacatalogV1EntryGroup{
			DisplayName: "rt group", Description: "kept",
		}).EntryGroupId("rt_group").Context(ctx).Do),
		gcpDo(groups.Entries.Create(group, &datacatalog.GoogleCloudDatacatalogV1Entry{
			DisplayName: "rt entry", Type: "FILESET",
			GcsFilesetSpec: &datacatalog.GoogleCloudDatacatalogV1GcsFilesetSpec{FilePatterns: []string{"gs://rt-bucket/*.csv"}},
			Schema: &datacatalog.GoogleCloudDatacatalogV1Schema{Columns: []*datacatalog.GoogleCloudDatacatalogV1ColumnSchema{
				{Column: "id", Type: "INT64", Mode: "REQUIRED"},
			}},
		}).EntryId("rt_entry").Context(ctx).Do),
		gcpDo(svc.Projects.Locations.TagTemplates.Create(gcpLocation, &datacatalog.GoogleCloudDatacatalogV1TagTemplate{
			DisplayName: "rt template",
			Fields: map[string]datacatalog.GoogleCloudDatacatalogV1TagTemplateField{
				"owner": {DisplayName: "Owner", IsRequired: true, Order: 1, Type: &datacatalog.GoogleCloudDatacatalogV1FieldType{
					PrimitiveType: "STRING",
				}},
				"tier": {Type: &datacatalog.GoogleCloudDatacatalogV1FieldType{
					EnumType: &datacatalog.GoogleCloudDatacatalogV1FieldTypeEnumType{
						AllowedValues: []*datacatalog.GoogleCloudDatacatalogV1FieldTypeEnumTypeEnumValue{
							{DisplayName: "GOLD"}, {DisplayName: "SILVER"},
						},
					},
				}},
			},
		}).TagTemplateId("rt_template").Context(ctx).Do),
	); err != nil {
		return nil, err
	}

	tag, err := groups.Entries.Tags.Create(entry, &datacatalog.GoogleCloudDatacatalogV1Tag{
		Template: template,
		Fields: map[string]datacatalog.GoogleCloudDatacatalogV1TagField{
			"owner": {StringValue: "rt-team"},
			"tier":  {EnumValue: &datacatalog.GoogleCloudDatacatalogV1TagFieldEnumValue{DisplayName: "GOLD"}},
		},
	}).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"group": group, "entry": entry, "template": template, "tag": tag.Name}, nil
}

// datacatalogWant is what datacatalogCreate wrote, as datacatalogRead reports
// it.
func datacatalogWant() servetest.Observed {
	return servetest.Observed{
		"entry.displayName":                                              `"rt entry"`,
		"entry.gcsFilesetSpec.filePatterns.0":                            `"gs://rt-bucket/*.csv"`,
		"entry.schema.columns.0.column":                                  `"id"`,
		"entry.schema.columns.0.mode":                                    `"REQUIRED"`,
		"entry.type":                                                     `"FILESET"`,
		"group.description":                                              `"kept"`,
		"group.displayName":                                              `"rt group"`,
		"tags.tags.0.fields.owner.stringValue":                           `"rt-team"`,
		"tags.tags.0.fields.tier.enumValue.displayName":                  `"GOLD"`,
		"tags.tags.0.template":                                           `"` + gcpLocation + `/tagTemplates/rt_template"`,
		"template.fields.owner.isRequired":                               "true",
		"template.fields.owner.order":                                    "1",
		"template.fields.owner.type.primitiveType":                       `"STRING"`,
		"template.fields.tier.type.enumType.allowedValues.1.displayName": `"SILVER"`,
	}
}

func datacatalogRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/", datacatalog.NewService)
	if err != nil {
		return nil, err
	}

	got, groups := newGCPReads(), svc.Projects.Locations.EntryGroups
	gcpGet(got, "group", groups.Get(r["group"]).Context(ctx).Do)
	gcpGet(got, "entry", groups.Entries.Get(r["entry"]).Context(ctx).Do)
	gcpGetSet(got, "tags", groups.Entries.Tags.List(r["entry"]).Context(ctx).Do,
		func(l *datacatalog.GoogleCloudDatacatalogV1ListTagsResponse) bool { return len(l.Tags) > 0 })
	gcpGet(got, "template", svc.Projects.Locations.TagTemplates.Get(r["template"]).Context(ctx).Do)

	return got.result()
}

func dataformCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/", dataform.NewService)
	if err != nil {
		return nil, err
	}

	name := gcpLocation + "/repositories/rt-dataform"

	repos := svc.Projects.Locations.Repositories

	return servetest.Ref{"repository": name}, gcpDo(repos.Create(gcpLocation, &dataform.Repository{
		DisplayName: "rt repository", Labels: map[string]string{"env": "prod"},
		ServiceAccount: "dataform@" + gcpProject + ".iam.gserviceaccount.com",
		GitRemoteSettings: &dataform.GitRemoteSettings{
			Url: "https://git.example.com/rt.git", DefaultBranch: "main",
			AuthenticationTokenSecretVersion: "projects/" + gcpProject + "/secrets/git/versions/1",
		},
		WorkspaceCompilationOverrides: &dataform.WorkspaceCompilationOverrides{DefaultDatabase: "rt-db", TablePrefix: "rt"},
	}).RepositoryId("rt-dataform").Context(ctx).Do)
}

// dataformWant is what dataformCreate wrote, as dataformRead reports it.
func dataformWant() servetest.Observed {
	return servetest.Observed{
		"repository.displayName": `"rt repository"`,
		"repository.gitRemoteSettings.authenticationTokenSecretVersion": `"projects/cloudemu-local/secrets/git/versions/1"`,
		"repository.gitRemoteSettings.defaultBranch":                    `"main"`,
		"repository.gitRemoteSettings.url":                              `"https://git.example.com/rt.git"`,
		"repository.labels.env":                                         `"prod"`,
		"repository.name":                                               `"` + gcpLocation + `/repositories/rt-dataform"`,
		"repository.serviceAccount":                                     `"dataform@cloudemu-local.iam.gserviceaccount.com"`,
		"repository.workspaceCompilationOverrides.defaultDatabase":      `"rt-db"`,
		"repository.workspaceCompilationOverrides.tablePrefix":          `"rt"`,
	}
}

func dataformRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/", dataform.NewService)
	if err != nil {
		return nil, err
	}

	got := newGCPReads()
	gcpGet(got, "repository", svc.Projects.Locations.Repositories.Get(r["repository"]).Context(ctx).Do)

	return got.result()
}

func datafusionCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/", datafusion.NewService)
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"instance": gcpLocation + "/instances/rt-datafusion"},
		gcpDo(svc.Projects.Locations.Instances.Create(gcpLocation, &datafusion.Instance{
			Type: "ENTERPRISE", Version: "6.9.2", DisplayName: "rt instance", Description: "kept",
			Labels: map[string]string{"env": "prod"}, EnableStackdriverLogging: true, PrivateInstance: true,
			Options:       map[string]string{"prod": "true"},
			NetworkConfig: &datafusion.NetworkConfig{Network: "default", IpAllocation: "10.89.0.0/22"},
		}).InstanceId("rt-datafusion").Context(ctx).Do)
}

// datafusionWant is what datafusionCreate wrote, as datafusionRead reports it.
func datafusionWant() servetest.Observed {
	return servetest.Observed{
		"instance.description":                `"kept"`,
		"instance.displayName":                `"rt instance"`,
		"instance.enableStackdriverLogging":   "true",
		"instance.labels.env":                 `"prod"`,
		"instance.name":                       `"projects/cloudemu-local/locations/us-central1/instances/rt-datafusion"`,
		"instance.networkConfig.ipAllocation": `"10.89.0.0/22"`,
		"instance.networkConfig.network":      `"default"`,
		"instance.options.prod":               `"true"`,
		"instance.privateInstance":            "true",
		"instance.type":                       `"ENTERPRISE"`,
		"instance.version":                    `"6.9.2"`,
	}
}

func datafusionRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/", datafusion.NewService)
	if err != nil {
		return nil, err
	}

	got := newGCPReads()
	gcpGet(got, "instance", svc.Projects.Locations.Instances.Get(r["instance"]).Context(ctx).Do)

	return got.result()
}

func dataplexCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/", dataplex.NewService)
	if err != nil {
		return nil, err
	}

	lake := gcpLocation + "/lakes/rt-lake"
	zone := lake + "/zones/rt-zone"
	lakes := svc.Projects.Locations.Lakes

	return servetest.Ref{"lake": lake, "zone": zone, "asset": zone + "/assets/rt-asset"}, errors.Join(
		gcpDo(lakes.Create(gcpLocation, &dataplex.GoogleCloudDataplexV1Lake{
			DisplayName: "rt lake", Description: "kept", Labels: map[string]string{"env": "prod"},
			Metastore: &dataplex.GoogleCloudDataplexV1LakeMetastore{Service: gcpLocation + "/services/rt-metastore"},
		}).LakeId("rt-lake").Context(ctx).Do),
		gcpDo(lakes.Zones.Create(lake, &dataplex.GoogleCloudDataplexV1Zone{
			Type: "CURATED", Description: "curated zone", Labels: map[string]string{"stage": "curated"},
			ResourceSpec: &dataplex.GoogleCloudDataplexV1ZoneResourceSpec{LocationType: "MULTI_REGION"},
			DiscoverySpec: &dataplex.GoogleCloudDataplexV1ZoneDiscoverySpec{
				Enabled: true, Schedule: "0 * * * *", ExcludePatterns: []string{"tmp/*"},
			},
		}).ZoneId("rt-zone").Context(ctx).Do),
		gcpDo(lakes.Zones.Assets.Create(zone, &dataplex.GoogleCloudDataplexV1Asset{
			Description: "bucket asset", Labels: map[string]string{"team": "data"},
			ResourceSpec: &dataplex.GoogleCloudDataplexV1AssetResourceSpec{
				Name: "projects/" + gcpProject + "/buckets/rt-assets", Type: "STORAGE_BUCKET",
			},
			DiscoverySpec: &dataplex.GoogleCloudDataplexV1AssetDiscoverySpec{Enabled: true, Schedule: "0 6 * * *"},
		}).AssetId("rt-asset").Context(ctx).Do),
	)
}

// dataplexWant is what dataplexCreate wrote, as dataplexRead reports it.
func dataplexWant() servetest.Observed {
	return servetest.Observed{
		"asset.description":                    `"bucket asset"`,
		"asset.discoverySpec.schedule":         `"0 6 * * *"`,
		"asset.labels.team":                    `"data"`,
		"asset.resourceSpec.name":              `"projects/cloudemu-local/buckets/rt-assets"`,
		"asset.resourceSpec.type":              `"STORAGE_BUCKET"`,
		"lake.description":                     `"kept"`,
		"lake.displayName":                     `"rt lake"`,
		"lake.labels.env":                      `"prod"`,
		"lake.metastore.service":               `"projects/cloudemu-local/locations/us-central1/services/rt-metastore"`,
		"zone.discoverySpec.enabled":           "true",
		"zone.discoverySpec.excludePatterns.0": `"tmp/*"`,
		"zone.discoverySpec.schedule":          `"0 * * * *"`,
		"zone.labels.stage":                    `"curated"`,
		"zone.resourceSpec.locationType":       `"MULTI_REGION"`,
		"zone.type":                            `"CURATED"`,
	}
}

func dataplexRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/", dataplex.NewService)
	if err != nil {
		return nil, err
	}

	got, lakes := newGCPReads(), svc.Projects.Locations.Lakes
	gcpGet(got, "lake", lakes.Get(r["lake"]).Context(ctx).Do)
	gcpGet(got, "zone", lakes.Zones.Get(r["zone"]).Context(ctx).Do)
	gcpGet(got, "asset", lakes.Zones.Assets.Get(r["asset"]).Context(ctx).Do)

	return got.result()
}

func dataprocCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/", dataproc.NewService)
	if err != nil {
		return nil, err
	}

	op, err := svc.Projects.Regions.Clusters.Create(gcpProject, gcpRegion, &dataproc.Cluster{
		ClusterName: "rt-dataproc", Labels: map[string]string{"env": "prod"},
		Config: &dataproc.ClusterConfig{
			GceClusterConfig: &dataproc.GceClusterConfig{ZoneUri: gcpZone, InternalIpOnly: true, Tags: []string{"rt"}},
			MasterConfig:     &dataproc.InstanceGroupConfig{NumInstances: 1, MachineTypeUri: "n1-standard-4"},
			WorkerConfig: &dataproc.InstanceGroupConfig{
				NumInstances: 3, MachineTypeUri: "n1-standard-8", DiskConfig: &dataproc.DiskConfig{BootDiskSizeGb: 200},
			},
			SoftwareConfig: &dataproc.SoftwareConfig{
				ImageVersion: "2.1-debian11", Properties: map[string]string{"spark:spark.executor.memory": "4g"},
			},
		},
	}).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"cluster": "rt-dataproc", "operation": op.Name}, nil
}

// dataprocWant is what dataprocCreate wrote, as dataprocRead reports it.
func dataprocWant() servetest.Observed {
	return servetest.Observed{
		"cluster.clusterName":                                                  `"rt-dataproc"`,
		"cluster.config.gceClusterConfig.internalIpOnly":                       "true",
		"cluster.config.gceClusterConfig.tags.0":                               `"rt"`,
		"cluster.config.masterConfig.numInstances":                             "1",
		"cluster.config.softwareConfig.imageVersion":                           `"2.1-debian11"`,
		"cluster.config.softwareConfig.properties.spark:spark.executor.memory": `"4g"`,
		"cluster.config.workerConfig.diskConfig.bootDiskSizeGb":                "200",
		"cluster.config.workerConfig.machineTypeUri":                           `"n1-standard-8"`,
		"cluster.config.workerConfig.numInstances":                             "3",
		"cluster.labels.env":                                                   `"prod"`,
		"operation.done":                                                       "true",
	}
}

func dataprocRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/", dataproc.NewService)
	if err != nil {
		return nil, err
	}

	got := newGCPReads()
	gcpGet(got, "cluster", svc.Projects.Regions.Clusters.Get(gcpProject, gcpRegion, r["cluster"]).Context(ctx).Do)
	gcpGet(got, "operation", svc.Projects.Regions.Operations.Get(r["operation"]).Context(ctx).Do)

	return got.result()
}

func managedkafkaCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/", managedkafka.NewService)
	if err != nil {
		return nil, err
	}

	cluster := gcpLocation + "/clusters/rt-kafka"
	clusters := svc.Projects.Locations.Clusters

	return servetest.Ref{"cluster": cluster, "topic": cluster + "/topics/rt-topic"}, errors.Join(
		gcpDo(clusters.Create(gcpLocation, &managedkafka.Cluster{
			Labels:         map[string]string{"env": "prod"},
			CapacityConfig: &managedkafka.CapacityConfig{VcpuCount: 6, MemoryBytes: 12 << 30},
			GcpConfig: &managedkafka.GcpConfig{AccessConfig: &managedkafka.AccessConfig{NetworkConfigs: []*managedkafka.NetworkConfig{
				{Subnet: "projects/" + gcpProject + "/regions/" + gcpRegion + "/subnetworks/default"},
			}}},
			RebalanceConfig: &managedkafka.RebalanceConfig{Mode: "AUTO_REBALANCE_ON_SCALE_UP"},
		}).ClusterId("rt-kafka").Context(ctx).Do),
		gcpDo(clusters.Topics.Create(cluster, &managedkafka.Topic{
			PartitionCount: 12, ReplicationFactor: 3, Configs: map[string]string{"cleanup.policy": "compact"},
		}).TopicId("rt-topic").Context(ctx).Do),
	)
}

// managedkafkaWant is what managedkafkaCreate wrote, as managedkafkaRead
// reports it.
func managedkafkaWant() servetest.Observed {
	return servetest.Observed{
		"cluster.capacityConfig.memoryBytes":                     `"12884901888"`,
		"cluster.capacityConfig.vcpuCount":                       `"6"`,
		"cluster.gcpConfig.accessConfig.networkConfigs.0.subnet": `"projects/cloudemu-local/regions/us-central1/subnetworks/default"`,
		"cluster.labels.env":                                     `"prod"`,
		"cluster.name":                                           `"projects/cloudemu-local/locations/us-central1/clusters/rt-kafka"`,
		"cluster.rebalanceConfig.mode":                           `"AUTO_REBALANCE_ON_SCALE_UP"`,
		"topic.configs.cleanup.policy":                           `"compact"`,
		"topic.partitionCount":                                   "12",
		"topic.replicationFactor":                                "3",
	}
}

func managedkafkaRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/", managedkafka.NewService)
	if err != nil {
		return nil, err
	}

	got, clusters := newGCPReads(), svc.Projects.Locations.Clusters
	gcpGet(got, "cluster", clusters.Get(r["cluster"]).Context(ctx).Do)
	gcpGet(got, "topic", clusters.Topics.Get(r["topic"]).Context(ctx).Do)

	return got.result()
}

func metastoreCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/", metastore.NewService)
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"service": gcpLocation + "/services/rt-metastore"},
		gcpDo(svc.Projects.Locations.Services.Create(gcpLocation, &metastore.Service{
			Tier: "ENTERPRISE", Port: 9090, ReleaseChannel: "CANARY", DatabaseType: "SPANNER",
			Labels: map[string]string{"env": "prod"}, Network: "projects/" + gcpProject + "/global/networks/default",
			HiveMetastoreConfig: &metastore.HiveMetastoreConfig{
				Version: "3.1.2", ConfigOverrides: map[string]string{"hive.metastore.warehouse.dir": "gs://rt/warehouse"},
			},
			MaintenanceWindow: &metastore.MaintenanceWindow{DayOfWeek: "SUNDAY", HourOfDay: 3},
			TelemetryConfig:   &metastore.TelemetryConfig{LogFormat: "JSON"},
		}).ServiceId("rt-metastore").Context(ctx).Do)
}

// metastoreWant is what metastoreCreate wrote, as metastoreRead reports it.
func metastoreWant() servetest.Observed {
	return servetest.Observed{
		"service.databaseType": `"SPANNER"`,
		"service.hiveMetastoreConfig.configOverrides.hive.metastore.warehouse.dir": `"gs://rt/warehouse"`,
		"service.hiveMetastoreConfig.version":                                      `"3.1.2"`,
		"service.labels.env":                                                       `"prod"`,
		"service.maintenanceWindow.dayOfWeek":                                      `"SUNDAY"`,
		"service.maintenanceWindow.hourOfDay":                                      "3",
		"service.network":                                                          `"projects/cloudemu-local/global/networks/default"`,
		"service.port":                                                             "9090",
		"service.releaseChannel":                                                   `"CANARY"`,
		"service.telemetryConfig.logFormat":                                        `"JSON"`,
		"service.tier":                                                             `"ENTERPRISE"`,
	}
}

func metastoreRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/", metastore.NewService)
	if err != nil {
		return nil, err
	}

	got := newGCPReads()
	gcpGet(got, "service", svc.Projects.Locations.Services.Get(r["service"]).Context(ctx).Do)

	return got.result()
}

func backupdrCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/", backupdr.NewService)
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"vault": gcpLocation + "/backupVaults/rt-vault"},
		gcpDo(svc.Projects.Locations.BackupVaults.Create(gcpLocation, &backupdr.BackupVault{
			Description: "kept", Labels: map[string]string{"env": "prod"}, Annotations: map[string]string{"owner": "rt"},
			BackupMinimumEnforcedRetentionDuration: "172800s", AccessRestriction: "WITHIN_PROJECT",
		}).BackupVaultId("rt-vault").Context(ctx).Do)
}

// backupdrWant is what backupdrCreate wrote, as backupdrRead reports it.
func backupdrWant() servetest.Observed {
	return servetest.Observed{
		"vault.accessRestriction":                      `"WITHIN_PROJECT"`,
		"vault.annotations.owner":                      `"rt"`,
		"vault.backupMinimumEnforcedRetentionDuration": `"172800s"`,
		"vault.description":                            `"kept"`,
		"vault.labels.env":                             `"prod"`,
		"vault.name":                                   `"projects/cloudemu-local/locations/us-central1/backupVaults/rt-vault"`,
	}
}

func backupdrRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/", backupdr.NewService)
	if err != nil {
		return nil, err
	}

	got := newGCPReads()
	gcpGet(got, "vault", svc.Projects.Locations.BackupVaults.Get(r["vault"]).Context(ctx).Do)

	return got.result()
}

// vertexaiName is the name of the resource a create operation made.
func vertexaiName(op *aiplatform.GoogleLongrunningOperation, err error) (string, error) {
	if err != nil {
		return "", err
	}

	return responseName(op.Response)
}

func vertexaiCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/", aiplatform.NewService)
	if err != nil {
		return nil, err
	}

	loc := svc.Projects.Locations

	dataset, err := vertexaiName(loc.Datasets.Create(gcpLocation, &aiplatform.GoogleCloudAiplatformV1Dataset{
		DisplayName: "rt dataset", Labels: map[string]string{"env": "prod"},
		MetadataSchemaUri: "gs://google-cloud-aiplatform/schema/dataset/metadata/tabular_1.0.0.yaml",
	}).Context(ctx).Do())
	if err != nil {
		return nil, err
	}

	model, err := vertexaiName(loc.Models.Upload(gcpLocation, &aiplatform.GoogleCloudAiplatformV1UploadModelRequest{
		Model: &aiplatform.GoogleCloudAiplatformV1Model{
			DisplayName: "rt model", Description: "kept", ArtifactUri: "gs://rt/model", Labels: map[string]string{"team": "ml"},
			ContainerSpec: &aiplatform.GoogleCloudAiplatformV1ModelContainerSpec{ImageUri: "gcr.io/rt/serve:1"},
		},
	}).Context(ctx).Do())
	if err != nil {
		return nil, err
	}

	endpoint, err := vertexaiName(loc.Endpoints.Create(gcpLocation, &aiplatform.GoogleCloudAiplatformV1Endpoint{
		DisplayName: "rt endpoint", Description: "serves rt", Labels: map[string]string{"env": "prod"},
	}).Context(ctx).Do())
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"dataset": dataset, "model": model, "endpoint": endpoint},
		gcpDo(loc.Endpoints.DeployModel(endpoint, &aiplatform.GoogleCloudAiplatformV1DeployModelRequest{
			DeployedModel: &aiplatform.GoogleCloudAiplatformV1DeployedModel{
				Model: model, DisplayName: "v1",
				DedicatedResources: &aiplatform.GoogleCloudAiplatformV1DedicatedResources{
					MachineSpec: &aiplatform.GoogleCloudAiplatformV1MachineSpec{MachineType: "n1-standard-4"}, MinReplicaCount: 2, MaxReplicaCount: 5,
				},
			},
		}).Context(ctx).Do)
}

// vertexaiWant is what vertexaiCreate wrote, as vertexaiRead reports it.
func vertexaiWant() servetest.Observed {
	return servetest.Observed{
		"dataset.displayName":       `"rt dataset"`,
		"dataset.labels.env":        `"prod"`,
		"dataset.metadataSchemaUri": `"gs://google-cloud-aiplatform/schema/dataset/metadata/tabular_1.0.0.yaml"`,
		"endpoint.deployedModels.0.dedicatedResources.machineSpec.machineType": `"n1-standard-4"`,
		"endpoint.deployedModels.0.dedicatedResources.maxReplicaCount":         "5",
		"endpoint.deployedModels.0.displayName":                                `"v1"`,
		"endpoint.description":                                                 `"serves rt"`,
		"endpoint.labels.env":                                                  `"prod"`,
		"model.artifactUri":                                                    `"gs://rt/model"`,
		"model.containerSpec.imageUri":                                         `"gcr.io/rt/serve:1"`,
		"model.description":                                                    `"kept"`,
		"model.labels.team":                                                    `"ml"`,
	}
}

func vertexaiRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/", aiplatform.NewService)
	if err != nil {
		return nil, err
	}

	got, loc := newGCPReads(), svc.Projects.Locations
	gcpGet(got, "dataset", loc.Datasets.Get(r["dataset"]).Context(ctx).Do)
	gcpGet(got, "model", loc.Models.Get(r["model"]).Context(ctx).Do)
	gcpGet(got, "endpoint", loc.Endpoints.Get(r["endpoint"]).Context(ctx).Do)

	return got.result()
}
