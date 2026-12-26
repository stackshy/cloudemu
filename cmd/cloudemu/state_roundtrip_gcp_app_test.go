//go:build unix

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"time"

	artifactregistry "google.golang.org/api/artifactregistry/v1"
	binaryauthorization "google.golang.org/api/binaryauthorization/v1"
	clouddeploy "google.golang.org/api/clouddeploy/v1"
	cloudscheduler "google.golang.org/api/cloudscheduler/v1"
	cloudtasks "google.golang.org/api/cloudtasks/v2"
	"google.golang.org/api/compute/v1"
	eventarc "google.golang.org/api/eventarc/v1"
	fcm "google.golang.org/api/fcm/v1"
	gkebackup "google.golang.org/api/gkebackup/v1"
	gkehub "google.golang.org/api/gkehub/v1"
	securesourcemanager "google.golang.org/api/securesourcemanager/v1"
	vpcaccess "google.golang.org/api/vpcaccess/v1"
	workflows "google.golang.org/api/workflows/v1"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// gcpAppRows are the state round-trip rows of the GCP application and
// delivery services. The Workflows handler serves no executions, so its row
// holds a workflow only.
func gcpAppRows() []servetest.Case {
	return []servetest.Case{
		{Name: "gcp/artifactregistry/repository+policy", Create: artifactCreate, Read: artifactRead, Want: artifactWant()},
		{Name: "gcp/binaryauthorization/policy+attestor", Create: binauthzCreate, Read: binauthzRead, Want: binauthzWant()},
		{Name: "gcp/clouddeploy/pipeline+target", Create: clouddeployCreate, Read: clouddeployRead, Want: clouddeployWant()},
		{Name: "gcp/cloudtasks/queue+task", Create: cloudtasksCreate, Read: cloudtasksRead, Want: cloudtasksWant()},
		{Name: "gcp/eventarc/trigger+channel+pipeline", Create: eventarcCreate, Read: eventarcRead, Want: eventarcWant()},
		{Name: "gcp/fcm/message", Create: fcmCreate, Read: fcmRead, Want: fcmWant()},
		{Name: "gcp/gkebackup/backup-plan+restore-plan", Create: gkebackupCreate, Read: gkebackupRead, Want: gkebackupWant()},
		{Name: "gcp/gkehub/membership+feature+fleet", Create: gkehubCreate, Read: gkehubRead, Want: gkehubWant()},
		{Name: "gcp/scheduler/job", Create: schedulerCreate, Read: schedulerRead, Want: schedulerWant()},
		{Name: "gcp/workflows/workflow", Create: workflowsCreate, Read: workflowsRead, Want: workflowsWant()},
		{Name: "gcp/vpcaccess/connector", Create: vpcaccessCreate, Read: vpcaccessRead, Want: vpcaccessWant()},
		{Name: "gcp/securesourcemanager/instance+repository+rule", Create: ssmCreate, Read: ssmRead, Want: ssmWant()},
	}
}

func artifactCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/", artifactregistry.NewService)
	if err != nil {
		return nil, err
	}

	name, repos := gcpLocation+"/repositories/rt-artifacts", svc.Projects.Locations.Repositories

	return servetest.Ref{"repository": name}, errors.Join(
		gcpDo(repos.Create(gcpLocation, &artifactregistry.Repository{
			Format: "DOCKER", Description: "kept", Labels: map[string]string{"env": "prod"}, CleanupPolicyDryRun: true,
			DockerConfig: &artifactregistry.DockerRepositoryConfig{ImmutableTags: true},
			CleanupPolicies: map[string]artifactregistry.CleanupPolicy{
				"keep-ten": {
					Id: "keep-ten", Action: "KEEP",
					MostRecentVersions: &artifactregistry.CleanupPolicyMostRecentVersions{KeepCount: 10},
				},
			},
		}).RepositoryId("rt-artifacts").Context(ctx).Do),
		gcpDo(repos.SetIamPolicy(name, &artifactregistry.SetIamPolicyRequest{Policy: &artifactregistry.Policy{
			Bindings: []*artifactregistry.Binding{{Role: "roles/artifactregistry.reader", Members: []string{"user:reader@example.com"}}},
		}}).Context(ctx).Do),
	)
}

// artifactWant is what artifactCreate wrote, as artifactRead reports it.
func artifactWant() servetest.Observed {
	return servetest.Observed{
		"policy.bindings.0.members.0":                                      `"user:reader@example.com"`,
		"policy.bindings.0.role":                                           `"roles/artifactregistry.reader"`,
		"repository.cleanupPolicies.keep-ten.action":                       `"KEEP"`,
		"repository.cleanupPolicies.keep-ten.mostRecentVersions.keepCount": "10",
		"repository.cleanupPolicyDryRun":                                   "true",
		"repository.description":                                           `"kept"`,
		"repository.dockerConfig.immutableTags":                            "true",
		"repository.format":                                                `"DOCKER"`,
		"repository.labels.env":                                            `"prod"`,
	}
}

func artifactRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/", artifactregistry.NewService)
	if err != nil {
		return nil, err
	}

	got, repos := newGCPReads(), svc.Projects.Locations.Repositories
	gcpGet(got, "repository", repos.Get(r["repository"]).Context(ctx).Do)
	gcpGetSet(got, "policy", repos.GetIamPolicy(r["repository"]).Context(ctx).Do,
		func(p *artifactregistry.Policy) bool { return len(p.Bindings) > 0 })

	return got.result()
}

func binauthzCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/", binaryauthorization.NewService)
	if err != nil {
		return nil, err
	}

	attestor := gcpProjectName + "/attestors/rt-attestor"

	return servetest.Ref{"policy": gcpProjectName + "/policy", "attestor": attestor}, errors.Join(
		gcpDo(svc.Projects.Attestors.Create(gcpProjectName, &binaryauthorization.Attestor{
			Description: "kept", UserOwnedGrafeasNote: &binaryauthorization.UserOwnedGrafeasNote{
				NoteReference: gcpProjectName + "/notes/rt-note",
				PublicKeys: []*binaryauthorization.AttestorPublicKey{{
					Id: "key-1", Comment: "release key",
					AsciiArmoredPgpPublicKey: "-----BEGIN PGP PUBLIC KEY BLOCK-----\nabc\n-----END PGP PUBLIC KEY BLOCK-----",
				}},
			},
		}).AttestorId("rt-attestor").Context(ctx).Do),
		gcpDo(svc.Projects.UpdatePolicy(gcpProjectName+"/policy", &binaryauthorization.Policy{
			Description: "kept", GlobalPolicyEvaluationMode: "ENABLE",
			AdmissionWhitelistPatterns: []*binaryauthorization.AdmissionWhitelistPattern{{NamePattern: "gcr.io/rt/*"}},
			DefaultAdmissionRule: &binaryauthorization.AdmissionRule{
				EvaluationMode: "REQUIRE_ATTESTATION", EnforcementMode: "ENFORCED_BLOCK_AND_AUDIT_LOG",
				RequireAttestationsBy: []string{attestor},
			},
			ClusterAdmissionRules: map[string]binaryauthorization.AdmissionRule{
				gcpRegion + ".rt-gke": {EvaluationMode: "ALWAYS_DENY", EnforcementMode: "DRYRUN_AUDIT_LOG_ONLY"},
			},
		}).Context(ctx).Do),
	)
}

// binauthzWant is what binauthzCreate wrote, as binauthzRead reports it.
func binauthzWant() servetest.Observed {
	return servetest.Observed{
		"attestor.description":                                           `"kept"`,
		"attestor.userOwnedGrafeasNote.noteReference":                    `"projects/cloudemu-local/notes/rt-note"`,
		"attestor.userOwnedGrafeasNote.publicKeys.0.comment":             `"release key"`,
		"policy.admissionWhitelistPatterns.0.namePattern":                `"gcr.io/rt/*"`,
		"policy.clusterAdmissionRules.us-central1.rt-gke.evaluationMode": `"ALWAYS_DENY"`,
		"policy.defaultAdmissionRule.enforcementMode":                    `"ENFORCED_BLOCK_AND_AUDIT_LOG"`,
		"policy.defaultAdmissionRule.evaluationMode":                     `"REQUIRE_ATTESTATION"`,
		"policy.defaultAdmissionRule.requireAttestationsBy.0":            `"projects/cloudemu-local/attestors/rt-attestor"`,
		"policy.description":                                             `"kept"`,
		"policy.globalPolicyEvaluationMode":                              `"ENABLE"`,
	}
}

func binauthzRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/", binaryauthorization.NewService)
	if err != nil {
		return nil, err
	}

	got := newGCPReads()
	gcpGet(got, "attestor", svc.Projects.Attestors.Get(r["attestor"]).Context(ctx).Do)
	gcpGetSet(got, "policy", svc.Projects.GetPolicy(r["policy"]).Context(ctx).Do,
		func(p *binaryauthorization.Policy) bool { return p.Description != "" })

	return got.result()
}

func clouddeployCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/", clouddeploy.NewService)
	if err != nil {
		return nil, err
	}

	loc := svc.Projects.Locations

	ref := servetest.Ref{
		"target": gcpLocation + "/targets/rt-prod", "pipeline": gcpLocation + "/deliveryPipelines/rt-pipeline",
	}

	return ref, errors.Join(
		gcpDo(loc.Targets.Create(gcpLocation, &clouddeploy.Target{
			Description: "production", RequireApproval: true, Labels: map[string]string{"env": "prod"},
			Gke: &clouddeploy.GkeCluster{Cluster: gcpLocation + "/clusters/rt-gke", InternalIp: true},
			ExecutionConfigs: []*clouddeploy.ExecutionConfig{{
				Usages: []string{"RENDER", "DEPLOY"}, ServiceAccount: "deploy@" + gcpProject + ".iam.gserviceaccount.com",
			}},
		}).TargetId("rt-prod").Context(ctx).Do),
		gcpDo(loc.DeliveryPipelines.Create(gcpLocation, &clouddeploy.DeliveryPipeline{
			Description: "rt delivery", Labels: map[string]string{"app": "rt"}, Annotations: map[string]string{"owner": "rt"},
			SerialPipeline: &clouddeploy.SerialPipeline{Stages: []*clouddeploy.Stage{{
				TargetId: "rt-prod", Profiles: []string{"prod"},
				Strategy: &clouddeploy.Strategy{Standard: &clouddeploy.Standard{Verify: true}},
			}}},
		}).DeliveryPipelineId("rt-pipeline").Context(ctx).Do),
	)
}

// clouddeployWant is what clouddeployCreate wrote, as clouddeployRead reports
// it.
func clouddeployWant() servetest.Observed {
	return servetest.Observed{
		"pipeline.annotations.owner":                                `"rt"`,
		"pipeline.description":                                      `"rt delivery"`,
		"pipeline.labels.app":                                       `"rt"`,
		"pipeline.serialPipeline.stages.0.profiles.0":               `"prod"`,
		"pipeline.serialPipeline.stages.0.strategy.standard.verify": "true",
		"pipeline.serialPipeline.stages.0.targetId":                 `"rt-prod"`,
		"target.description":                                        `"production"`,
		"target.executionConfigs.0.serviceAccount":                  `"deploy@cloudemu-local.iam.gserviceaccount.com"`,
		"target.executionConfigs.0.usages.1":                        `"DEPLOY"`,
		"target.gke.cluster":                                        `"projects/cloudemu-local/locations/us-central1/clusters/rt-gke"`,
		"target.gke.internalIp":                                     "true",
		"target.labels.env":                                         `"prod"`,
		"target.requireApproval":                                    "true",
	}
}

func clouddeployRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/", clouddeploy.NewService)
	if err != nil {
		return nil, err
	}

	got := newGCPReads()
	gcpGet(got, "target", svc.Projects.Locations.Targets.Get(r["target"]).Context(ctx).Do)
	gcpGet(got, "pipeline", svc.Projects.Locations.DeliveryPipelines.Get(r["pipeline"]).Context(ctx).Do)

	return got.result()
}

func cloudtasksCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/", cloudtasks.NewService)
	if err != nil {
		return nil, err
	}

	queue, queues := gcpLocation+"/queues/rt-queue", svc.Projects.Locations.Queues
	task := queue + "/tasks/rt-task"

	// The task stays queued: its schedule time is a week away.
	return servetest.Ref{"queue": queue, "task": task}, errors.Join(
		gcpDo(queues.Create(gcpLocation, &cloudtasks.Queue{
			Name:                     queue,
			RateLimits:               &cloudtasks.RateLimits{MaxDispatchesPerSecond: 7.5, MaxConcurrentDispatches: 3},
			RetryConfig:              &cloudtasks.RetryConfig{MaxAttempts: 4, MinBackoff: "2s", MaxBackoff: "90s", MaxDoublings: 5},
			StackdriverLoggingConfig: &cloudtasks.StackdriverLoggingConfig{SamplingRatio: 0.5},
		}).Context(ctx).Do),
		gcpDo(queues.Tasks.Create(queue, &cloudtasks.CreateTaskRequest{Task: &cloudtasks.Task{
			Name: task, ScheduleTime: time.Now().Add(7 * 24 * time.Hour).UTC().Format(time.RFC3339), DispatchDeadline: "60s",
			HttpRequest: &cloudtasks.HttpRequest{
				Url: "https://rt.example.com/task", HttpMethod: "PUT", Headers: map[string]string{"X-Rt": "kept"}, Body: "a2VwdA==",
			},
		}}).Context(ctx).Do),
	)
}

// cloudtasksWant is what cloudtasksCreate wrote, as cloudtasksRead reports it.
func cloudtasksWant() servetest.Observed {
	return servetest.Observed{
		"queue.rateLimits.maxConcurrentDispatches":     "3",
		"queue.rateLimits.maxDispatchesPerSecond":      "7.5",
		"queue.retryConfig.maxAttempts":                "4",
		"queue.retryConfig.maxBackoff":                 `"90s"`,
		"queue.retryConfig.maxDoublings":               "5",
		"queue.retryConfig.minBackoff":                 `"2s"`,
		"queue.stackdriverLoggingConfig.samplingRatio": "0.5",
		"task.dispatchDeadline":                        `"60s"`,
		"task.httpRequest.body":                        `"a2VwdA=="`,
		"task.httpRequest.headers.X-Rt":                `"kept"`,
		"task.httpRequest.httpMethod":                  `"PUT"`,
		"task.httpRequest.url":                         `"https://rt.example.com/task"`,
		"task.name":                                    `"projects/cloudemu-local/locations/us-central1/queues/rt-queue/tasks/rt-task"`,
	}
}

func cloudtasksRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/", cloudtasks.NewService)
	if err != nil {
		return nil, err
	}

	got, queues := newGCPReads(), svc.Projects.Locations.Queues
	gcpGet(got, "queue", queues.Get(r["queue"]).Context(ctx).Do)
	gcpGet(got, "task", queues.Tasks.Get(r["task"]).ResponseView("FULL").Context(ctx).Do)

	return got.result()
}

func eventarcCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/", eventarc.NewService)
	if err != nil {
		return nil, err
	}

	loc := svc.Projects.Locations
	channel := gcpLocation + "/channels/rt-channel"

	ref := servetest.Ref{
		"trigger": gcpLocation + "/triggers/rt-trigger", "channel": channel,
		"pipeline": gcpLocation + "/pipelines/rt-events",
	}

	return ref, errors.Join(
		gcpDo(loc.Triggers.Create(gcpLocation, &eventarc.Trigger{
			Labels: map[string]string{"env": "prod"}, ServiceAccount: "events@" + gcpProject + ".iam.gserviceaccount.com",
			EventFilters: []*eventarc.EventFilter{
				{Attribute: "type", Value: "google.cloud.storage.object.v1.finalized"},
				{Attribute: "bucket", Value: "rt-bucket"},
			},
			Destination: &eventarc.Destination{HttpEndpoint: &eventarc.HttpEndpoint{Uri: "http://10.0.0.8/events"}},
		}).TriggerId("rt-trigger").Context(ctx).Do),
		gcpDo(loc.Channels.Create(gcpLocation, &eventarc.Channel{
			Name: channel, Provider: gcpLocation + "/providers/datadog", Labels: map[string]string{"team": "events"},
		}).ChannelId("rt-channel").Context(ctx).Do),
		gcpDo(loc.Pipelines.Create(gcpLocation, &eventarc.Pipeline{
			DisplayName: "rt pipeline", Labels: map[string]string{"env": "prod"},
			Destinations: []*eventarc.GoogleCloudEventarcV1PipelineDestination{{
				HttpEndpoint: &eventarc.GoogleCloudEventarcV1PipelineDestinationHttpEndpoint{Uri: "https://rt.example.com/hook"},
			}},
		}).PipelineId("rt-events").Context(ctx).Do),
	)
}

// eventarcWant is what eventarcCreate wrote, as eventarcRead reports it.
func eventarcWant() servetest.Observed {
	return servetest.Observed{
		"channel.labels.team":                      `"events"`,
		"channel.provider":                         `"projects/cloudemu-local/locations/us-central1/providers/datadog"`,
		"pipeline.destinations.0.httpEndpoint.uri": `"https://rt.example.com/hook"`,
		"pipeline.displayName":                     `"rt pipeline"`,
		"pipeline.labels.env":                      `"prod"`,
		"trigger.destination.httpEndpoint.uri":     `"http://10.0.0.8/events"`,
		"trigger.eventFilters.1.value":             `"rt-bucket"`,
		"trigger.labels.env":                       `"prod"`,
		"trigger.serviceAccount":                   `"events@cloudemu-local.iam.gserviceaccount.com"`,
	}
}

func eventarcRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/", eventarc.NewService)
	if err != nil {
		return nil, err
	}

	got, loc := newGCPReads(), svc.Projects.Locations
	gcpGet(got, "trigger", loc.Triggers.Get(r["trigger"]).Context(ctx).Do)
	gcpGet(got, "channel", loc.Channels.Get(r["channel"]).Context(ctx).Do)
	gcpGet(got, "pipeline", loc.Pipelines.Get(r["pipeline"]).Context(ctx).Do)

	return got.result()
}

func fcmCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/", fcm.NewService)
	if err != nil {
		return nil, err
	}

	m, err := svc.Projects.Messages.Send(gcpProjectName, &fcm.SendMessageRequest{Message: &fcm.Message{
		Topic: "rt-news", Data: map[string]string{"link": "/kept"},
		Notification: &fcm.Notification{Title: "rt title", Body: "rt body"},
	}}).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"message": path.Base(m.Name)}, nil
}

// fcmWant is what fcmCreate wrote, as fcmRead reports it.
func fcmWant() servetest.Observed {
	return servetest.Observed{
		"message.Attributes.link": `"/kept"`,
		"message.Message":         `"rt body"`,
		"message.Subject":         `"rt title"`,
		"message.TopicID":         `"rt-news"`,
		"topic.Name":              `"rt-news"`,
	}
}

// fcmRead reads the sent message from the admin export: the FCM API, like the
// real one, has no read of a sent message.
func fcmRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	b, err := e.Inst.Admin().Export(ctx)
	if err != nil {
		return nil, err
	}

	var snap struct {
		Providers struct {
			GCP struct {
				Services struct {
					FCM struct {
						Topics map[string]struct {
							Info     map[string]any   `json:"info"`
							Messages []map[string]any `json:"messages"`
						} `json:"topics"`
					} `json:"fcm"`
				} `json:"services"`
			} `json:"gcp"`
		} `json:"providers"`
	}

	if err := json.Unmarshal(b, &snap); err != nil {
		return nil, err
	}

	for _, topic := range snap.Providers.GCP.Services.FCM.Topics {
		for _, m := range topic.Messages {
			if m["ID"] != r["message"] {
				continue
			}

			obs := servetest.Observed{}

			return obs, errors.Join(observe(obs, "topic", topic.Info), observe(obs, "message", m))
		}
	}

	return nil, fmt.Errorf("%w: message %s is not in the export", servetest.ErrNotFound, r["message"])
}

func gkebackupCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/", gkebackup.NewService)
	if err != nil {
		return nil, err
	}

	loc, cluster := svc.Projects.Locations, gcpLocation+"/clusters/rt-gke"
	backup, restore := gcpLocation+"/backupPlans/rt-backup", gcpLocation+"/restorePlans/rt-restore"

	return servetest.Ref{"backup": backup, "restore": restore}, errors.Join(
		gcpDo(loc.BackupPlans.Create(gcpLocation, &gkebackup.BackupPlan{
			Cluster: cluster, Description: "nightly", Labels: map[string]string{"env": "prod"},
			BackupConfig:    &gkebackup.BackupConfig{AllNamespaces: true, IncludeVolumeData: true, IncludeSecrets: true},
			BackupSchedule:  &gkebackup.Schedule{CronSchedule: "0 3 * * *"},
			RetentionPolicy: &gkebackup.RetentionPolicy{BackupDeleteLockDays: 1, BackupRetainDays: 30},
		}).BackupPlanId("rt-backup").Context(ctx).Do),
		gcpDo(loc.RestorePlans.Create(gcpLocation, &gkebackup.RestorePlan{
			BackupPlan: backup, Cluster: cluster, Description: "dr restore", Labels: map[string]string{"purpose": "dr"},
			RestoreConfig: &gkebackup.RestoreConfig{
				AllNamespaces: true, ClusterResourceConflictPolicy: "USE_EXISTING_VERSION",
				NamespacedResourceRestoreMode: "DELETE_AND_RESTORE", VolumeDataRestorePolicy: "RESTORE_VOLUME_DATA_FROM_BACKUP",
			},
		}).RestorePlanId("rt-restore").Context(ctx).Do),
	)
}

// gkebackupWant is what gkebackupCreate wrote, as gkebackupRead reports it.
func gkebackupWant() servetest.Observed {
	return servetest.Observed{
		"backup.backupConfig.includeSecrets":                  "true",
		"backup.backupSchedule.cronSchedule":                  `"0 3 * * *"`,
		"backup.cluster":                                      `"projects/cloudemu-local/locations/us-central1/clusters/rt-gke"`,
		"backup.description":                                  `"nightly"`,
		"backup.labels.env":                                   `"prod"`,
		"backup.retentionPolicy.backupRetainDays":             "30",
		"restore.backupPlan":                                  `"projects/cloudemu-local/locations/us-central1/backupPlans/rt-backup"`,
		"restore.description":                                 `"dr restore"`,
		"restore.labels.purpose":                              `"dr"`,
		"restore.restoreConfig.namespacedResourceRestoreMode": `"DELETE_AND_RESTORE"`,
	}
}

func gkebackupRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/", gkebackup.NewService)
	if err != nil {
		return nil, err
	}

	got := newGCPReads()
	gcpGet(got, "backup", svc.Projects.Locations.BackupPlans.Get(r["backup"]).Context(ctx).Do)
	gcpGet(got, "restore", svc.Projects.Locations.RestorePlans.Get(r["restore"]).Context(ctx).Do)

	return got.result()
}

func gkehubCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/", gkehub.NewService)
	if err != nil {
		return nil, err
	}

	loc, membership := svc.Projects.Locations, gcpGlobalLocation+"/memberships/rt-member"

	ref := servetest.Ref{
		"membership": membership, "feature": gcpGlobalLocation + "/features/multiclusteringress",
		"fleet": gcpGlobalLocation + "/fleets/default",
	}

	return ref, errors.Join(
		gcpDo(loc.Fleets.Create(gcpGlobalLocation, &gkehub.Fleet{DisplayName: "rt fleet"}).Context(ctx).Do),
		gcpDo(loc.Memberships.Create(gcpGlobalLocation, &gkehub.Membership{
			Description: "kept", ExternalId: "rt-external", Labels: map[string]string{"env": "prod"},
			Endpoint: &gkehub.MembershipEndpoint{GkeCluster: &gkehub.GkeCluster{
				ResourceLink: "//container.googleapis.com/" + gcpLocation + "/clusters/rt-gke",
			}},
			Authority: &gkehub.Authority{Issuer: "https://container.googleapis.com/v1/" + gcpLocation + "/clusters/rt-gke"},
		}).MembershipId("rt-member").Context(ctx).Do),
		gcpDo(loc.Features.Create(gcpGlobalLocation, &gkehub.Feature{
			Labels: map[string]string{"team": "platform"},
			Spec: &gkehub.CommonFeatureSpec{
				Multiclusteringress: &gkehub.MultiClusterIngressFeatureSpec{ConfigMembership: membership},
			},
		}).FeatureId("multiclusteringress").Context(ctx).Do),
	)
}

// gkehubWant is what gkehubCreate wrote, as gkehubRead reports it.
func gkehubWant() servetest.Observed {
	return servetest.Observed{
		"feature.labels.team":                               `"platform"`,
		"feature.spec.multiclusteringress.configMembership": `"projects/cloudemu-local/locations/global/memberships/rt-member"`,
		"fleet.displayName":                                 `"rt fleet"`,
		"membership.authority.issuer": `"https://container.googleapis.com/v1/projects/cloudemu-local/locations/` +
			`us-central1/clusters/rt-gke"`,
		"membership.description": `"kept"`,
		"membership.endpoint.gkeCluster.resourceLink": `"//container.googleapis.com/projects/cloudemu-local/locations/` +
			`us-central1/clusters/rt-gke"`,
		"membership.externalId": `"rt-external"`,
		"membership.labels.env": `"prod"`,
	}
}

func gkehubRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/", gkehub.NewService)
	if err != nil {
		return nil, err
	}

	got, loc := newGCPReads(), svc.Projects.Locations
	gcpGet(got, "fleet", loc.Fleets.Get(r["fleet"]).Context(ctx).Do)
	gcpGet(got, "membership", loc.Memberships.Get(r["membership"]).Context(ctx).Do)
	gcpGet(got, "feature", loc.Features.Get(r["feature"]).Context(ctx).Do)

	return got.result()
}

func schedulerCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/", cloudscheduler.NewService)
	if err != nil {
		return nil, err
	}

	name, jobs := gcpLocation+"/jobs/rt-job", svc.Projects.Locations.Jobs

	return servetest.Ref{"job": name}, errors.Join(
		gcpDo(jobs.Create(gcpLocation, &cloudscheduler.Job{
			Name: name, Description: "kept", Schedule: "30 2 * * 1", TimeZone: "Europe/Berlin", AttemptDeadline: "240s",
			HttpTarget: &cloudscheduler.HttpTarget{
				Uri: "https://rt.example.com/job", HttpMethod: "PUT", Headers: map[string]string{"X-Rt": "kept"}, Body: "a2VwdA==",
				OidcToken: &cloudscheduler.OidcToken{
					ServiceAccountEmail: "jobs@" + gcpProject + ".iam.gserviceaccount.com", Audience: "https://rt.example.com",
				},
			},
			RetryConfig: &cloudscheduler.RetryConfig{RetryCount: 3, MinBackoffDuration: "10s", MaxDoublings: 2},
		}).Context(ctx).Do),
		gcpDo(jobs.Pause(name, &cloudscheduler.PauseJobRequest{}).Context(ctx).Do),
	)
}

// schedulerWant is what schedulerCreate wrote, as schedulerRead reports it.
func schedulerWant() servetest.Observed {
	return servetest.Observed{
		"job.attemptDeadline":                          `"240s"`,
		"job.description":                              `"kept"`,
		"job.httpTarget.body":                          `"a2VwdA=="`,
		"job.httpTarget.headers.X-Rt":                  `"kept"`,
		"job.httpTarget.httpMethod":                    `"PUT"`,
		"job.httpTarget.oidcToken.audience":            `"https://rt.example.com"`,
		"job.httpTarget.oidcToken.serviceAccountEmail": `"jobs@cloudemu-local.iam.gserviceaccount.com"`,
		"job.httpTarget.uri":                           `"https://rt.example.com/job"`,
		"job.retryConfig.maxDoublings":                 "2",
		"job.retryConfig.minBackoffDuration":           `"10s"`,
		"job.retryConfig.retryCount":                   "3",
		"job.schedule":                                 `"30 2 * * 1"`,
		"job.state":                                    `"PAUSED"`,
		"job.timeZone":                                 `"Europe/Berlin"`,
	}
}

func schedulerRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/", cloudscheduler.NewService)
	if err != nil {
		return nil, err
	}

	got := newGCPReads()
	gcpGet(got, "job", svc.Projects.Locations.Jobs.Get(r["job"]).Context(ctx).Do)

	return got.result()
}

func workflowsCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/", workflows.NewService)
	if err != nil {
		return nil, err
	}

	name, flows := gcpLocation+"/workflows/rt-workflow", svc.Projects.Locations.Workflows

	// The patch makes a second revision, so the row also keeps the revision.
	return servetest.Ref{"workflow": name}, errors.Join(
		gcpDo(flows.Create(gcpLocation, &workflows.Workflow{
			Description: "kept", Labels: map[string]string{"env": "prod"}, CallLogLevel: "LOG_ERRORS_ONLY",
			ServiceAccount: "flows@" + gcpProject + ".iam.gserviceaccount.com", UserEnvVars: map[string]string{"STAGE": "prod"},
			SourceContents: "main:\n  steps:\n  - done:\n      return: first\n",
		}).WorkflowId("rt-workflow").Context(ctx).Do),
		gcpDo(flows.Patch(name, &workflows.Workflow{
			SourceContents: "main:\n  steps:\n  - done:\n      return: kept\n",
		}).UpdateMask("sourceContents").Context(ctx).Do),
	)
}

// workflowsWant is what workflowsCreate wrote, as workflowsRead reports it.
func workflowsWant() servetest.Observed {
	return servetest.Observed{
		"workflow.callLogLevel":      `"LOG_ERRORS_ONLY"`,
		"workflow.description":       `"kept"`,
		"workflow.labels.env":        `"prod"`,
		"workflow.serviceAccount":    `"flows@cloudemu-local.iam.gserviceaccount.com"`,
		"workflow.sourceContents":    `"main:\n  steps:\n  - done:\n      return: kept\n"`,
		"workflow.state":             `"ACTIVE"`,
		"workflow.userEnvVars.STAGE": `"prod"`,
	}
}

func workflowsRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/", workflows.NewService)
	if err != nil {
		return nil, err
	}

	got := newGCPReads()
	gcpGet(got, "workflow", svc.Projects.Locations.Workflows.Get(r["workflow"]).Context(ctx).Do)

	return got.result()
}

func vpcaccessCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/", vpcaccess.NewService)
	if err != nil {
		return nil, err
	}

	net, err := gcpClient(ctx, e.Inst, "/compute/v1/", compute.NewService)
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"connector": gcpLocation + "/connectors/rt-connector"}, errors.Join(
		gcpDo(net.Networks.Insert(gcpProject, &compute.Network{Name: "rt-access", AutoCreateSubnetworks: true}).Context(ctx).Do),
		gcpDo(svc.Projects.Locations.Connectors.Create(gcpLocation, &vpcaccess.Connector{
			Network: "rt-access", IpCidrRange: "10.90.0.0/28", MachineType: "e2-standard-4", MinInstances: 3, MaxInstances: 7,
		}).ConnectorId("rt-connector").Context(ctx).Do),
	)
}

// vpcaccessWant is what vpcaccessCreate wrote, as vpcaccessRead reports it.
func vpcaccessWant() servetest.Observed {
	return servetest.Observed{
		"connector.ipCidrRange":  `"10.90.0.0/28"`,
		"connector.machineType":  `"e2-standard-4"`,
		"connector.maxInstances": "7",
		"connector.minInstances": "3",
		"connector.name":         `"projects/cloudemu-local/locations/us-central1/connectors/rt-connector"`,
		"connector.network":      `"rt-access"`,
	}
}

func vpcaccessRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/", vpcaccess.NewService)
	if err != nil {
		return nil, err
	}

	got := newGCPReads()
	gcpGet(got, "connector", svc.Projects.Locations.Connectors.Get(r["connector"]).Context(ctx).Do)

	return got.result()
}

func ssmCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/", securesourcemanager.NewService)
	if err != nil {
		return nil, err
	}

	loc := svc.Projects.Locations
	instance, repo := gcpLocation+"/instances/rt-ssm", gcpLocation+"/repositories/rt-repo"

	return servetest.Ref{"instance": instance, "repository": repo, "rule": repo + "/branchRules/rt-main"}, errors.Join(
		gcpDo(loc.Instances.Create(gcpLocation, &securesourcemanager.Instance{
			Labels: map[string]string{"env": "prod"},
		}).InstanceId("rt-ssm").Context(ctx).Do),
		gcpDo(loc.Repositories.Create(gcpLocation, &securesourcemanager.Repository{
			Instance: instance, Description: "kept",
		}).RepositoryId("rt-repo").Context(ctx).Do),
		gcpDo(loc.Repositories.BranchRules.Create(repo, &securesourcemanager.BranchRule{
			IncludePattern: "main", RequirePullRequest: true, MinimumApprovalsCount: 2, MinimumReviewsCount: 2,
			RequiredStatusChecks: []*securesourcemanager.Check{{Context: "ci"}},
		}).BranchRuleId("rt-main").Context(ctx).Do),
	)
}

// ssmWant is what ssmCreate wrote, as ssmRead reports it.
func ssmWant() servetest.Observed {
	return servetest.Observed{
		"instance.labels.env":                 `"prod"`,
		"instance.name":                       `"projects/cloudemu-local/locations/us-central1/instances/rt-ssm"`,
		"repository.description":              `"kept"`,
		"repository.instance":                 `"projects/cloudemu-local/locations/us-central1/instances/rt-ssm"`,
		"rule.includePattern":                 `"main"`,
		"rule.minimumApprovalsCount":          "2",
		"rule.minimumReviewsCount":            "2",
		"rule.requirePullRequest":             "true",
		"rule.requiredStatusChecks.0.context": `"ci"`,
	}
}

func ssmRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/", securesourcemanager.NewService)
	if err != nil {
		return nil, err
	}

	got, loc := newGCPReads(), svc.Projects.Locations
	gcpGet(got, "instance", loc.Instances.Get(r["instance"]).Context(ctx).Do)
	gcpGet(got, "repository", loc.Repositories.Get(r["repository"]).Context(ctx).Do)
	gcpGet(got, "rule", loc.Repositories.BranchRules.Get(r["rule"]).Context(ctx).Do)

	return got.result()
}
