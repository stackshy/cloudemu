//go:build unix

package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	btadminpb "cloud.google.com/go/bigtable/admin/apiv2/adminpb"
	gcpfirestore "cloud.google.com/go/firestore"
	fsadmin "cloud.google.com/go/firestore/apiv1/admin"
	"cloud.google.com/go/firestore/apiv1/admin/adminpb"
	"cloud.google.com/go/longrunning/autogen/longrunningpb"
	"cloud.google.com/go/storage"
	apigateway "google.golang.org/api/apigateway/v1"
	billingbudgets "google.golang.org/api/billingbudgets/v1"
	cloudasset "google.golang.org/api/cloudasset/v1"
	cloudbilling "google.golang.org/api/cloudbilling/v1"
	cloudfunctions "google.golang.org/api/cloudfunctions/v1"
	functionsv2 "google.golang.org/api/cloudfunctions/v2"
	crm "google.golang.org/api/cloudresourcemanager/v3"
	"google.golang.org/api/compute/v1"
	"google.golang.org/api/container/v1"
	datastream "google.golang.org/api/datastream/v1"
	"google.golang.org/api/dns/v1"
	file "google.golang.org/api/file/v1"
	"google.golang.org/api/googleapi"
	gcpiam "google.golang.org/api/iam/v1"
	"google.golang.org/api/iamcredentials/v1"
	monitoring "google.golang.org/api/monitoring/v3"
	"google.golang.org/api/option"
	"google.golang.org/api/pubsub/v1"
	redis "google.golang.org/api/redis/v1"
	run "google.golang.org/api/run/v2"
	servicenetworking "google.golang.org/api/servicenetworking/v1"
	"google.golang.org/api/serviceusage/v1"
	spanner "google.golang.org/api/spanner/v1"
	"google.golang.org/api/sqladmin/v1"
	storagev1 "google.golang.org/api/storage/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/stackshy/cloudemu/v2/internal/ipalloc"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// gcpRows are the GCP and gRPC state round-trip rows. They use
// serve's --project-id (the default cloudemu-local, or the one a row passes)
// and make sure it exists with sdkconfig.EnsureGCPProject first.
func gcpRows() []servetest.Case {
	return []servetest.Case{
		{Name: "gcp/gcs/bucket+object", Create: gcsCreate, Read: gcsRead, Check: gcsCheck, Want: gcsWant()},
		{Name: "gcp/project/delete-requested", Create: projectDeletedCreate, Read: projectDeletedRead, Want: projectDeletedWant()},
		{Name: "gcp/resourcemanager/lien", Create: lienCreate, Read: lienRead, Want: lienWant()},
		{Name: "gcp/pubsub/topic+subscription", Create: pubsubCreate, Read: pubsubRead, Want: pubsubWant()},
		{Name: "gcp/pubsub/schema", Create: schemaCreate, Read: schemaRead, Check: schemaCheck, Want: schemaWant()},
		{
			// Its own project, so its own instance: Check restores the server.
			Name: "gcp/pubsub/ack-id-after-restore", Flags: []string{"--project-id", ackProject},
			Create: ackIDCreate, Read: ackIDRead, Check: ackIDCheck, Want: ackIDWant(),
		},
		{
			Name: "gcp/monitoring/timeseries", Create: timeSeriesCreate, Read: timeSeriesRead, Check: timeSeriesCheck,
			Want: timeSeriesWant(),
		},
		{Name: "gcp/pubsub/seek", Create: seekCreate, Read: seekRead, Check: seekCheck, Want: seekWant()},
		{
			Name: "gcp/pubsub/dead-letter", Create: deadLetterCreate, Read: deadLetterRead, Check: deadLetterCheck, Want: deadLetterWant(),
		},
		{Name: "gcp/firestore/database+document", Create: firestoreCreate, Read: firestoreRead, Want: firestoreWant()},
		{Name: "gcp/sql/instance", Create: sqlCreate, Read: sqlRead, Want: sqlWant()},
		{Name: "gcp/compute/network", Create: networkCreate, Read: networkRead, Want: networkWant()},
		{Name: "gcp/vpc/default-network", Create: defaultNetCreate, Read: defaultNetRead, Want: defaultNetWant()},
		{Name: "gcp/vpc/firewall", Create: firewallCreate, Read: firewallRead, Want: firewallWant()},
		{Name: "gcp/vpc/peering+range", Create: vpcPeeringCreate, Read: vpcPeeringRead, Want: vpcPeeringWant()},
		{Name: "gcp/clouddns/change", Create: dnsChangeCreate, Read: dnsChangeRead, Check: dnsChangeCheck, Want: dnsChangeWant()},
		{Name: "gcp/operation/gke", Create: gkeOpCreate, Read: gkeOpRead, Want: gkeOpWant()},
		{Name: "gcp/operation/resourcemanager", Create: crmOpCreate, Read: crmOpRead, Want: crmOpWant()},
		{Name: "gcp/operation/cloudasset-export", Create: exportOpCreate, Read: exportOpRead, Want: exportOpWant()},
		{Name: "gcp/operation/servicenetworking", Create: snOpCreate, Read: snOpRead, Want: snOpWant()},
		{
			Name: "gcp/operation/compute", Create: computeOpCreate, Read: computeOpRead, Want: computeOpWant(),
		},
		{
			Name: "gcp/operation/compute-zone", Create: zoneOpCreate, Read: zoneOpRead, Want: zoneOpWant(),
		},
		{Name: "gcp/operation/sql", Create: sqlOpCreate, Read: sqlOpRead, Want: sqlOpWant()},
		{
			Name: "gcp/operation/name-not-reused-sql", Create: sqlNamesCreate, Read: sqlNamesRead, Check: sqlNamesCheck,
			Want: sqlNamesWant(),
		},
		{
			Name: "gcp/operation/firestore-admin", Create: firestoreOpCreate, Read: firestoreOpRead, Want: firestoreOpWant(),
		},
		{
			Name: "gcp/operation/name-not-reused-firestore", Create: firestoreNamesCreate, Read: firestoreNamesRead,
			Check: firestoreNamesCheck, Want: firestoreNamesWant(),
		},
		{
			Name: "gcp/cloudrun/list-operations", Create: runOpsCreate, Read: runOpsRead, Want: runOpsWant(),
		},
		{Name: "gcp/operation/apigateway", Create: apiOpCreate, Read: apiOpRead, Want: apiOpWant()},
		{
			Name: "gcp/operation/cancel-delete", Create: cancelDeleteCreate, Read: cancelDeleteRead, Check: cancelDeleteCheck,
			Want: cancelDeleteWant(),
		},
		{Name: "gcp/operation/datastream", Create: profileOpCreate, Read: profileOpRead, Want: profileOpWant()},
		{Name: "gcp/operation/memorystore", Create: redisOpCreate, Read: redisOpRead, Want: redisOpWant()},
		{Name: "gcp/operation/spanner", Create: spannerOpCreate, Read: spannerOpRead, Want: spannerOpWant()},
		{
			Name: "gcp/bigtable/table-grpc", Clouds: []servetest.Cloud{servetest.GCPGRPC},
			Create: bigtableTableCreate, Read: bigtableTableRead,
			Want: bigtableTableWant(),
		},
		{
			Name: "gcp/operation/bigtable-grpc", Clouds: []servetest.Cloud{servetest.GCPGRPC},
			Create: bigtableOpCreate, Read: bigtableOpRead,
			Want: bigtableOpWant(),
		},
		{
			// Its own project, so its own instance: Check resets the server.
			Name: "gcp/compute/ip-after-reset", Flags: []string{"--project-id", s108Project},
			Create: ipCreate, Read: ipRead, Check: ipCheck,
			Want: ipWant(),
		},
		{
			Name: "gcp/compute/ip-not-reused-after-restore", Create: ipRestoreCreate, Read: ipRestoreRead, Check: ipRestoreCheck,
			Want: ipRestoreWant(),
		},
		{Name: "gcp/filestore/instance", Create: filestoreCreate, Read: filestoreRead, Want: filestoreWant()},
		{Name: "gcp/operation/filestore", Create: filestoreOpCreate, Read: filestoreOpRead, Want: filestoreOpWant()},
		{Name: "gcp/cloudbilling/account+budget+project", Create: billingCreate, Read: billingRead, Want: billingWant()},
		{Name: "gcp/servicenetworking/connection", Create: snConnectionCreate, Read: snConnectionRead, Want: snConnectionWant()},
		{Name: "gcp/serviceusage/service", Create: suCreate, Read: suRead, Want: suWant()},
		{Name: "gcp/operation/serviceusage", Create: suOpCreate, Read: suOpRead, Want: suOpWant()},
		{Name: "gcp/cloudasset/feed", Create: assetFeedCreate, Read: assetFeedRead, Want: assetFeedWant()},
		{
			Name: "gcp/cloudfunctions/upload-url", Create: uploadURLCreate, Read: uploadURLRead, Check: uploadURLCheck,
			Want: uploadURLWant(),
		},
		{
			Name: "gcp/cloudfunctions/gen2-function", Create: gen2Create, Read: gen2Read, Check: gen2Check,
			Want: gen2Want(),
		},
		{
			Name: "gcp/gcs/resumable-session", Create: resumableCreate, Read: resumableRead, Check: resumableCheck,
			Want: resumableWant(),
		},
		{
			Name: "gcp/oauth/token", EnforceAuth: true, Create: accessTokenCreate, Read: accessTokenRead, Check: accessTokenCheck,
			Want: servetest.Observed{"bucket": s81Bucket},
		},
	}
}

const (
	gcpProject = "cloudemu-local"
	gcpRegion  = "us-central1"
	gcpZone    = "us-central1-a"
)

// gcpOpts points a REST client at the GCP listener plus the API's path
// prefix.
func gcpOpts(inst *servetest.Instance, suffix string) []option.ClientOption {
	return sdkconfig.GCP(inst.URL[servetest.GCP]+suffix, inst.HTTPClient(), "")
}

func gcpEnsureProject(ctx context.Context, inst *servetest.Instance, project string) error {
	return sdkconfig.EnsureGCPProject(ctx, gcpOpts(inst, "/"), project)
}

// observeProto adds every leaf of a proto message to obs under prefix.
func observeProto(obs servetest.Observed, prefix string, m proto.Message) error {
	b, err := protojson.Marshal(m)
	if err != nil {
		return err
	}

	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}

	return observe(obs, prefix, v)
}

const (
	s60Bucket = "rt-gcs-bucket"
	s60Object = "kept/object.txt"
	s60Body   = "gcs body kept across the round trip"
)

func gcsClient(ctx context.Context, inst *servetest.Instance) (*storage.Client, error) {
	return storage.NewClient(ctx, gcpOpts(inst, "/storage/v1/")...)
}

func gcsCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	c, err := gcsClient(ctx, e.Inst)
	if err != nil {
		return nil, err
	}

	defer c.Close()

	b := c.Bucket(s60Bucket)
	if err := b.Create(ctx, gcpProject, &storage.BucketAttrs{Location: "US", Labels: map[string]string{"env": "prod"}}); err != nil {
		return nil, err
	}

	w := b.Object(s60Object).NewWriter(ctx)
	w.ContentType = "text/plain"
	w.Metadata = map[string]string{"owner": "rt"}

	if _, err := io.WriteString(w, s60Body); err != nil {
		return nil, err
	}

	if err := w.Close(); err != nil {
		return nil, err
	}

	return servetest.Ref{"bucket": s60Bucket, "object": s60Object}, nil
}

// gcsWant is what gcsCreate wrote, as gcsRead reports it.
func gcsWant() servetest.Observed {
	return servetest.Observed{
		"bucket.label.env":   "prod",
		"bucket.location":    "US",
		"object.contentType": "text/plain",
		"object.md5":         "4fa7445ac6e66f9f358da3ca8924f13a",
		"object.meta.owner":  "rt",
		"object.size":        "35",
	}
}

func gcsRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c, err := gcsClient(ctx, e.Inst)
	if err != nil {
		return nil, err
	}

	defer c.Close()

	ba, err := c.Bucket(r["bucket"]).Attrs(ctx)
	if err != nil {
		return nil, notFound(err)
	}

	oa, err := c.Bucket(r["bucket"]).Object(r["object"]).Attrs(ctx)
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{
		"bucket.created": fmtTime(&ba.Created), "bucket.location": ba.Location, "bucket.storageClass": ba.StorageClass,
		"bucket.metageneration": fmt.Sprint(ba.MetaGeneration), "bucket.projectNumber": fmt.Sprint(ba.ProjectNumber),
		"object.generation": fmt.Sprint(oa.Generation), "object.metageneration": fmt.Sprint(oa.Metageneration),
		"object.size": fmt.Sprint(oa.Size), "object.md5": fmt.Sprintf("%x", oa.MD5), "object.crc32c": fmt.Sprint(oa.CRC32C),
		"object.created": fmtTime(&oa.Created), "object.updated": fmtTime(&oa.Updated), "object.contentType": oa.ContentType,
		"object.etag": oa.Etag,
	}

	for k, v := range ba.Labels {
		obs["bucket.label."+k] = v
	}

	for k, v := range oa.Metadata {
		obs["object.meta."+k] = v
	}

	return obs, nil
}

func gcsCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	c, err := gcsClient(ctx, e.Inst)
	if err != nil {
		return err
	}

	defer c.Close()

	rd, err := c.Bucket(r["bucket"]).Object(r["object"]).NewReader(ctx)
	if err != nil {
		return err
	}

	defer rd.Close()

	b, err := io.ReadAll(rd)
	if err != nil {
		return err
	}

	if string(b) != s60Body {
		return fmt.Errorf("%w: object body %q, want %q", errMismatch, b, s60Body)
	}

	return nil
}

const (
	s61Topic = "projects/" + gcpProject + "/topics/rt-topic"
	s61Sub   = "projects/" + gcpProject + "/subscriptions/rt-subscription"
)

func pubsubCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	svc, err := pubsub.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	if _, err := svc.Projects.Topics.Create(s61Topic, &pubsub.Topic{Labels: map[string]string{"env": "prod"}}).Context(ctx).Do(); err != nil {
		return nil, err
	}

	if _, err := svc.Projects.Subscriptions.Create(s61Sub, &pubsub.Subscription{
		Topic: s61Topic, AckDeadlineSeconds: 45, Labels: map[string]string{"team": "events"},
	}).Context(ctx).Do(); err != nil {
		return nil, err
	}

	return servetest.Ref{"topic": s61Topic, "subscription": s61Sub}, nil
}

// pubsubWant is what pubsubCreate wrote, as pubsubRead reports it.
func pubsubWant() servetest.Observed {
	return servetest.Observed{
		"subscription.ackDeadlineSeconds": "45",
		"subscription.labels.team":        `"events"`,
		"subscription.name":               `"projects/cloudemu-local/subscriptions/rt-subscription"`,
		"subscription.topic":              `"projects/cloudemu-local/topics/rt-topic"`,
		"topic.labels.env":                `"prod"`,
		"topic.name":                      `"projects/cloudemu-local/topics/rt-topic"`,
	}
}

func pubsubRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := pubsub.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	t, err := svc.Projects.Topics.Get(r["topic"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	s, err := svc.Projects.Subscriptions.Get(r["subscription"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}
	if err := observe(obs, "topic", t); err != nil {
		return nil, err
	}

	return obs, observe(obs, "subscription", s)
}

const (
	rtSchema    = "projects/" + gcpProject + "/schemas/rt-schema"
	rtSchemaDef = `{"type":"record","name":"Order","fields":[{"name":"id","type":"string"}]}`
)

func pubsubClient(ctx context.Context, e *servetest.Env) (*pubsub.Service, error) {
	return pubsub.NewService(ctx, gcpOpts(e.Inst, "/")...)
}

func schemaCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	svc, err := pubsubClient(ctx, e)
	if err != nil {
		return nil, err
	}

	sc, err := svc.Projects.Schemas.Create("projects/"+gcpProject, &pubsub.Schema{Type: "AVRO", Definition: rtSchemaDef}).
		SchemaId("rt-schema").Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"schema": sc.Name}, nil
}

// schemaWant is what schemaCreate wrote, as schemaRead reports it.
func schemaWant() servetest.Observed {
	return servetest.Observed{
		"schema.definition": strconv.Quote(rtSchemaDef),
		"schema.name":       strconv.Quote(rtSchema),
		"schema.type":       `"AVRO"`,
	}
}

func schemaRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := pubsubClient(ctx, e)
	if err != nil {
		return nil, err
	}

	sc, err := svc.Projects.Schemas.Get(r["schema"]).View("FULL").Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}

	return obs, observe(obs, "schema", sc)
}

// schemaCheck runs after the round trip: a topic that uses the schema accepts a
// message that conforms to it and rejects one that does not.
func schemaCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	svc, err := pubsubClient(ctx, e)
	if err != nil {
		return err
	}

	const topic = "projects/" + gcpProject + "/topics/rt-schema-topic"

	if _, err := svc.Projects.Topics.Create(topic, &pubsub.Topic{
		SchemaSettings: &pubsub.SchemaSettings{Schema: r["schema"], Encoding: "JSON"},
	}).Context(ctx).Do(); err != nil {
		return err
	}

	for body, ok := range map[string]bool{`{"id":"7"}`: true, `{"id":7}`: false} {
		if err := pubsubPublish(ctx, svc, topic, body); (err == nil) != ok {
			return fmt.Errorf("%w: publish %s: %v, want accepted %t", errMismatch, body, err, ok)
		}
	}

	return nil
}

func pubsubPublish(ctx context.Context, svc *pubsub.Service, topic, body string) error {
	_, err := svc.Projects.Topics.Publish(topic, &pubsub.PublishRequest{
		Messages: []*pubsub.PubsubMessage{{Data: base64.StdEncoding.EncodeToString([]byte(body))}},
	}).Context(ctx).Do()

	return err
}

const (
	ackProject = "cloudemu-ack-ids"
	ackTopic   = "projects/" + ackProject + "/topics/rt-ack-topic"
	ackSub     = "projects/" + ackProject + "/subscriptions/rt-ack-subscription"
)

func ackIDCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, ackProject); err != nil {
		return nil, err
	}

	svc, err := pubsubClient(ctx, e)
	if err != nil {
		return nil, err
	}

	if _, err := svc.Projects.Topics.Create(ackTopic, &pubsub.Topic{}).Context(ctx).Do(); err != nil {
		return nil, err
	}

	if _, err := svc.Projects.Subscriptions.Create(ackSub, &pubsub.Subscription{Topic: ackTopic, AckDeadlineSeconds: 600}).
		Context(ctx).Do(); err != nil {
		return nil, err
	}

	if err := pubsubPublish(ctx, svc, ackTopic, "first"); err != nil {
		return nil, err
	}

	id, err := ackPull(ctx, svc)
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"subscription": ackSub, "ackId": id}, nil
}

// ackPull pulls the one message the subscription should have ready and returns
// its ack id.
func ackPull(ctx context.Context, svc *pubsub.Service) (string, error) {
	resp, err := svc.Projects.Subscriptions.Pull(ackSub, &pubsub.PullRequest{MaxMessages: 10}).Context(ctx).Do()
	if err != nil {
		return "", err
	}

	if len(resp.ReceivedMessages) != 1 {
		return "", fmt.Errorf("%w: pulled %d messages, want 1", errMismatch, len(resp.ReceivedMessages))
	}

	return resp.ReceivedMessages[0].AckId, nil
}

// ackIDWant is what ackIDCreate wrote, as ackIDRead reports it.
func ackIDWant() servetest.Observed {
	return servetest.Observed{
		"subscription.ackDeadlineSeconds": "600",
		"subscription.name":               strconv.Quote(ackSub),
		"subscription.topic":              strconv.Quote(ackTopic),
	}
}

func ackIDRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := pubsubClient(ctx, e)
	if err != nil {
		return nil, err
	}

	s, err := svc.Projects.Subscriptions.Get(r["subscription"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}

	return obs, observe(obs, "subscription", s)
}

// ackIDCheck runs after the round trip. The message pulled before it is
// delivered again under a new ack id. Then the server goes back to a state
// saved before more pulls: an ack id handed out since must not name another
// message, or a late acknowledge would drop it.
func ackIDCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	svc, err := pubsubClient(ctx, e)
	if err != nil {
		return err
	}

	saved, err := e.Inst.Admin().Export(ctx)
	if err != nil {
		return err
	}

	seen := map[string]bool{r["ackId"]: true}

	for range 2 {
		id, err := ackPull(ctx, svc)
		if err != nil {
			return err
		}

		if seen[id] {
			return fmt.Errorf("%w: ack id reused: %s", errMismatch, id)
		}

		seen[id] = true

		code, body, err := e.Inst.Admin().Restore(ctx, saved)
		if err != nil {
			return err
		}

		if code != http.StatusOK {
			return fmt.Errorf("%w: restore: HTTP %d %s", errMismatch, code, body)
		}
	}

	return nil
}

const (
	rtSeekTopic    = "projects/" + gcpProject + "/topics/rt-seek-topic"
	rtSeekSub      = "projects/" + gcpProject + "/subscriptions/rt-seek-subscription"
	rtSeekSnapshot = "projects/" + gcpProject + "/snapshots/rt-seek-snapshot"
	rtSeekBody     = "before the snapshot"
)

// seekCreate takes a snapshot while a message is unacknowledged, then
// acknowledges the message.
func seekCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	svc, err := pubsubClient(ctx, e)
	if err != nil {
		return nil, err
	}

	if _, err := svc.Projects.Topics.Create(rtSeekTopic, &pubsub.Topic{}).Context(ctx).Do(); err != nil {
		return nil, err
	}

	if _, err := svc.Projects.Subscriptions.Create(rtSeekSub, &pubsub.Subscription{Topic: rtSeekTopic}).Context(ctx).Do(); err != nil {
		return nil, err
	}

	if err := pubsubPublish(ctx, svc, rtSeekTopic, rtSeekBody); err != nil {
		return nil, err
	}

	if _, err := svc.Projects.Snapshots.Create(rtSeekSnapshot, &pubsub.CreateSnapshotRequest{
		Subscription: rtSeekSub, Labels: map[string]string{"env": "prod"},
	}).Context(ctx).Do(); err != nil {
		return nil, err
	}

	if err := seekPullAck(ctx, svc, rtSeekBody); err != nil {
		return nil, err
	}

	return servetest.Ref{"snapshot": rtSeekSnapshot}, nil
}

// seekPullAck pulls and acknowledges what the subscription has ready, which
// must be the messages with the given bodies.
func seekPullAck(ctx context.Context, svc *pubsub.Service, want ...string) error {
	resp, err := svc.Projects.Subscriptions.Pull(rtSeekSub, &pubsub.PullRequest{MaxMessages: 10}).Context(ctx).Do()
	if err != nil {
		return err
	}

	var got, ids []string

	for _, m := range resp.ReceivedMessages {
		body, err := base64.StdEncoding.DecodeString(m.Message.Data)
		if err != nil {
			return err
		}

		got, ids = append(got, string(body)), append(ids, m.AckId)
	}

	if !slices.Equal(got, want) {
		return fmt.Errorf("%w: pulled %q, want %q", errMismatch, got, want)
	}

	if len(ids) == 0 {
		return nil
	}

	_, err = svc.Projects.Subscriptions.Acknowledge(rtSeekSub, &pubsub.AcknowledgeRequest{AckIds: ids}).Context(ctx).Do()

	return err
}

// seekWant is what seekCreate wrote, as seekRead reports it.
func seekWant() servetest.Observed {
	return servetest.Observed{
		"snapshot.labels.env": `"prod"`,
		"snapshot.name":       strconv.Quote(rtSeekSnapshot),
		"snapshot.topic":      strconv.Quote(rtSeekTopic),
	}
}

func seekRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := pubsubClient(ctx, e)
	if err != nil {
		return nil, err
	}

	s, err := svc.Projects.Snapshots.Get(r["snapshot"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}

	return obs, observe(obs, "snapshot", s)
}

// seekCheck runs after the round trip: the acknowledged message stays away
// until the subscription seeks to the snapshot, which brings it back.
func seekCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	svc, err := pubsubClient(ctx, e)
	if err != nil {
		return err
	}

	if err := seekPullAck(ctx, svc); err != nil {
		return err
	}

	if _, err := svc.Projects.Subscriptions.Seek(rtSeekSub, &pubsub.SeekRequest{Snapshot: r["snapshot"]}).Context(ctx).Do(); err != nil {
		return err
	}

	return seekPullAck(ctx, svc, rtSeekBody)
}

const (
	rtDLTopic    = "projects/" + gcpProject + "/topics/rt-dl-topic"
	rtDLDead     = "projects/" + gcpProject + "/topics/rt-dl-dead"
	rtDLSub      = "projects/" + gcpProject + "/subscriptions/rt-dl-subscription"
	rtDLDeadSub  = "projects/" + gcpProject + "/subscriptions/rt-dl-dead-subscription"
	rtDLAttempts = 5
)

// deadLetterCreate publishes one message that matches the subscription's filter
// and one that does not, and returns the first one until a single delivery
// attempt is left.
func deadLetterCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	svc, err := pubsubClient(ctx, e)
	if err != nil {
		return nil, err
	}

	for _, name := range []string{rtDLTopic, rtDLDead} {
		if _, err := svc.Projects.Topics.Create(name, &pubsub.Topic{}).Context(ctx).Do(); err != nil {
			return nil, err
		}
	}

	for name, sub := range map[string]*pubsub.Subscription{
		rtDLDeadSub: {Topic: rtDLDead},
		rtDLSub: {
			Topic: rtDLTopic, Filter: `attributes.kind = "order"`, MessageRetentionDuration: "1200s",
			DeadLetterPolicy: &pubsub.DeadLetterPolicy{DeadLetterTopic: rtDLDead, MaxDeliveryAttempts: rtDLAttempts},
		},
	} {
		if _, err := svc.Projects.Subscriptions.Create(name, sub).Context(ctx).Do(); err != nil {
			return nil, err
		}
	}

	if err := deadLetterPublish(ctx, svc, "poison"); err != nil {
		return nil, err
	}

	for attempt := int64(1); attempt < rtDLAttempts; attempt++ {
		if err := deadLetterNack(ctx, svc, "poison", attempt); err != nil {
			return nil, err
		}
	}

	return servetest.Ref{"subscription": rtDLSub}, nil
}

// deadLetterPublish publishes body as an order, and a refund that the filter
// leaves out.
func deadLetterPublish(ctx context.Context, svc *pubsub.Service, body string) error {
	_, err := svc.Projects.Topics.Publish(rtDLTopic, &pubsub.PublishRequest{Messages: []*pubsub.PubsubMessage{
		{Data: base64.StdEncoding.EncodeToString([]byte("refund")), Attributes: map[string]string{"kind": "refund"}},
		{Data: base64.StdEncoding.EncodeToString([]byte(body)), Attributes: map[string]string{"kind": "order"}},
	}}).Context(ctx).Do()

	return err
}

// deadLetterNack pulls the one message the filtered subscription has ready and
// returns it for redelivery.
func deadLetterNack(ctx context.Context, svc *pubsub.Service, body string, attempt int64) error {
	msg, err := deadLetterPull(ctx, svc, rtDLSub, body)
	if err != nil {
		return err
	}

	if msg.DeliveryAttempt != attempt {
		return fmt.Errorf("%w: delivery attempt %d, want %d", errMismatch, msg.DeliveryAttempt, attempt)
	}

	_, err = svc.Projects.Subscriptions.ModifyAckDeadline(rtDLSub, &pubsub.ModifyAckDeadlineRequest{
		AckIds: []string{msg.AckId}, ForceSendFields: []string{"AckDeadlineSeconds"},
	}).Context(ctx).Do()

	return err
}

// deadLetterPull pulls the one message sub should have ready.
func deadLetterPull(ctx context.Context, svc *pubsub.Service, sub, body string) (*pubsub.ReceivedMessage, error) {
	resp, err := svc.Projects.Subscriptions.Pull(sub, &pubsub.PullRequest{MaxMessages: 10}).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	if len(resp.ReceivedMessages) != 1 {
		return nil, fmt.Errorf("%w: pulled %d messages from %s, want 1", errMismatch, len(resp.ReceivedMessages), sub)
	}

	if got := resp.ReceivedMessages[0].Message.Data; got != base64.StdEncoding.EncodeToString([]byte(body)) {
		return nil, fmt.Errorf("%w: pulled %s from %s, want %q in base64", errMismatch, got, sub, body)
	}

	return resp.ReceivedMessages[0], nil
}

// deadLetterWant is what deadLetterCreate wrote, as deadLetterRead reports it.
func deadLetterWant() servetest.Observed {
	return servetest.Observed{
		"subscription.name":                                 strconv.Quote(rtDLSub),
		"subscription.topic":                                strconv.Quote(rtDLTopic),
		"subscription.filter":                               strconv.Quote(`attributes.kind = "order"`),
		"subscription.messageRetentionDuration":             `"1200s"`,
		"subscription.deadLetterPolicy.deadLetterTopic":     strconv.Quote(rtDLDead),
		"subscription.deadLetterPolicy.maxDeliveryAttempts": strconv.Itoa(rtDLAttempts),
	}
}

func deadLetterRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := pubsubClient(ctx, e)
	if err != nil {
		return nil, err
	}

	s, err := svc.Projects.Subscriptions.Get(r["subscription"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}

	return obs, observe(obs, "subscription", s)
}

// deadLetterCheck runs after the round trip: the attempts made before it count,
// so the next failed one moves the message to the dead letter topic, and the
// filter still leaves a refund out.
func deadLetterCheck(ctx context.Context, e *servetest.Env, _ servetest.Ref) error {
	svc, err := pubsubClient(ctx, e)
	if err != nil {
		return err
	}

	if err := deadLetterNack(ctx, svc, "poison", rtDLAttempts); err != nil {
		return err
	}

	dead, err := deadLetterPull(ctx, svc, rtDLDeadSub, "poison")
	if err != nil {
		return err
	}

	const count = "CloudPubSubDeadLetterSourceDeliveryCount"
	if got := dead.Message.Attributes[count]; got != strconv.Itoa(rtDLAttempts) {
		return fmt.Errorf("%w: %s = %q, want %d", errMismatch, count, got, rtDLAttempts)
	}

	if err := deadLetterPublish(ctx, svc, "next"); err != nil {
		return err
	}

	_, err = deadLetterPull(ctx, svc, rtDLSub, "next")

	return err
}

const (
	s62Database   = "projects/" + gcpProject + "/databases/rt-firestore"
	s62Collection = "rt-cities"
	s62Doc        = "sf"
)

func firestoreAdmin(ctx context.Context, inst *servetest.Instance) (*fsadmin.FirestoreAdminClient, error) {
	return fsadmin.NewFirestoreAdminRESTClient(ctx, gcpOpts(inst, "")...)
}

func firestoreCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	ac, err := firestoreAdmin(ctx, e.Inst)
	if err != nil {
		return nil, err
	}

	defer ac.Close()

	op, err := ac.CreateDatabase(ctx, &adminpb.CreateDatabaseRequest{
		Parent: "projects/" + gcpProject, DatabaseId: "rt-firestore",
		Database: &adminpb.Database{Type: adminpb.Database_FIRESTORE_NATIVE, LocationId: gcpRegion},
	})
	if err != nil {
		return nil, err
	}

	if _, err := op.Wait(ctx); err != nil {
		return nil, err
	}

	dc, err := gcpfirestore.NewRESTClient(ctx, gcpProject, gcpOpts(e.Inst, "")...)
	if err != nil {
		return nil, err
	}

	defer dc.Close()

	if _, err := dc.Collection(s62Collection).Doc(s62Doc).Set(ctx, map[string]any{
		"name": "San Francisco", "population": 815201, "tags": []any{"coastal", "hilly"},
	}); err != nil {
		return nil, err
	}

	return servetest.Ref{"database": s62Database}, nil
}

// firestoreWant is what firestoreCreate wrote, as firestoreRead reports it.
func firestoreWant() servetest.Observed {
	return servetest.Observed{
		"database.locationId":      `"us-central1"`,
		"database.name":            `"projects/cloudemu-local/databases/rt-firestore"`,
		"database.type":            `"FIRESTORE_NATIVE"`,
		"document.data.name":       `"San Francisco"`,
		"document.data.population": "815201",
		"document.data.tags.0":     `"coastal"`,
		"document.data.tags.1":     `"hilly"`,
	}
}

func firestoreRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	ac, err := firestoreAdmin(ctx, e.Inst)
	if err != nil {
		return nil, err
	}

	defer ac.Close()

	db, err := ac.GetDatabase(ctx, &adminpb.GetDatabaseRequest{Name: r["database"]})
	if err != nil {
		return nil, notFound(err)
	}

	dc, err := gcpfirestore.NewRESTClient(ctx, gcpProject, gcpOpts(e.Inst, "")...)
	if err != nil {
		return nil, err
	}

	defer dc.Close()

	snap, err := dc.Collection(s62Collection).Doc(s62Doc).Get(ctx)
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{
		"document.created": fmtTime(&snap.CreateTime), "document.updated": fmtTime(&snap.UpdateTime),
	}

	if err := observe(obs, "document.data", snap.Data()); err != nil {
		return nil, err
	}

	return obs, observeProto(obs, "database", db)
}

const (
	s76Database  = "rt-fs-op"
	s103Database = "rt-fs-names"
)

// createFirestoreDatabase creates a database and returns the name of the
// operation.
func createFirestoreDatabase(ctx context.Context, ac *fsadmin.FirestoreAdminClient, id string) (string, error) {
	op, err := ac.CreateDatabase(ctx, &adminpb.CreateDatabaseRequest{
		Parent: "projects/" + gcpProject, DatabaseId: id,
		Database: &adminpb.Database{Type: adminpb.Database_FIRESTORE_NATIVE, LocationId: gcpRegion},
	})
	if err != nil {
		return "", err
	}

	return op.Name(), nil
}

func firestoreDatabaseOp(ctx context.Context, e *servetest.Env, id string) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	ac, err := firestoreAdmin(ctx, e.Inst)
	if err != nil {
		return nil, err
	}

	defer ac.Close()

	name, err := createFirestoreDatabase(ctx, ac, id)
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"operation": name}, nil
}

func firestoreOpCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	return firestoreDatabaseOp(ctx, e, s76Database)
}

// firestoreOpWant is what firestoreOpCreate wrote, as firestoreOpRead reports it.
func firestoreOpWant() servetest.Observed {
	return servetest.Observed{
		"database.name": `"projects/cloudemu-local/databases/rt-fs-op"`, "database.locationId": `"us-central1"`,
	}
}

// firestoreOpRead polls the operation: it is done and answers with the database.
func firestoreOpRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	ac, err := firestoreAdmin(ctx, e.Inst)
	if err != nil {
		return nil, err
	}

	defer ac.Close()

	db, err := ac.CreateDatabaseOperation(r["operation"]).Poll(ctx)
	if err != nil {
		return nil, notFound(err)
	}

	if db == nil {
		return nil, fmt.Errorf("%w: operation %s is not done", errMismatch, r["operation"])
	}

	obs := servetest.Observed{}

	return obs, observeProto(obs, "database", db)
}

func firestoreNamesCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	return firestoreDatabaseOp(ctx, e, s103Database)
}

// firestoreNamesWant is what firestoreNamesCreate wrote, as firestoreNamesRead
// reports it.
func firestoreNamesWant() servetest.Observed {
	return servetest.Observed{"database.name": `"projects/cloudemu-local/databases/rt-fs-names"`}
}

func firestoreNamesRead(ctx context.Context, e *servetest.Env, _ servetest.Ref) (servetest.Observed, error) {
	ac, err := firestoreAdmin(ctx, e.Inst)
	if err != nil {
		return nil, err
	}

	defer ac.Close()

	db, err := ac.GetDatabase(ctx, &adminpb.GetDatabaseRequest{Name: "projects/" + gcpProject + "/databases/" + s103Database})
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}

	return obs, observeProto(obs, "database", db)
}

// firestoreNamesCheck creates more databases: none of their operations may have
// the last part of the name from before the round trip.
func firestoreNamesCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	ac, err := firestoreAdmin(ctx, e.Inst)
	if err != nil {
		return err
	}

	defer ac.Close()

	names := make([]string, 0, s103Restarts)

	for i := range s103Restarts {
		name, err := createFirestoreDatabase(ctx, ac, fmt.Sprintf("%s-%d", s103Database, i))
		if err != nil {
			return err
		}

		names = append(names, path.Base(name))
	}

	return namesNotReused([]string{path.Base(r["operation"])}, names)
}

const s63Instance = "rt-sql"

func sqlCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	svc, err := sqladmin.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	if _, err := svc.Instances.Insert(gcpProject, &sqladmin.DatabaseInstance{
		Name: s63Instance, DatabaseVersion: "POSTGRES_15", Region: gcpRegion,
		Settings: &sqladmin.Settings{Tier: "db-f1-micro", UserLabels: map[string]string{"env": "prod"}},
	}).Context(ctx).Do(); err != nil {
		return nil, err
	}

	return servetest.Ref{"instance": s63Instance}, nil
}

// sqlWant is what sqlCreate wrote, as sqlRead reports it.
func sqlWant() servetest.Observed {
	return servetest.Observed{
		"instance.databaseVersion":         `"POSTGRES_15"`,
		"instance.name":                    `"rt-sql"`,
		"instance.region":                  `"us-central1"`,
		"instance.settings.tier":           `"db-f1-micro"`,
		"instance.settings.userLabels.env": `"prod"`,
	}
}

func sqlRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := sqladmin.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	got, err := svc.Instances.Get(gcpProject, r["instance"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}

	return obs, observe(obs, "instance", got)
}

const (
	s64Network = "rt-network"
	s64VM      = "rt-net-vm"
	s64Account = "rt-net@cloudemu-local.iam.gserviceaccount.com"
	s64Subnet  = "rt-subnet"
)

func networkCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	svc, err := compute.NewService(ctx, gcpOpts(e.Inst, "/compute/v1/")...)
	if err != nil {
		return nil, err
	}

	if _, err := svc.Networks.Insert(gcpProject, &compute.Network{
		Name: s64Network, AutoCreateSubnetworks: false, ForceSendFields: []string{"AutoCreateSubnetworks"},
		RoutingConfig: &compute.NetworkRoutingConfig{RoutingMode: "REGIONAL"},
	}).Context(ctx).Do(); err != nil {
		return nil, err
	}

	if _, err := svc.Subnetworks.Insert(gcpProject, gcpRegion, &compute.Subnetwork{
		Name: s64Subnet, Network: "projects/" + gcpProject + "/global/networks/" + s64Network, IpCidrRange: "10.64.0.0/24",
	}).Context(ctx).Do(); err != nil {
		return nil, err
	}

	if _, err := svc.Instances.Insert(gcpProject, gcpZone, &compute.Instance{
		Name: s64VM, MachineType: "zones/" + gcpZone + "/machineTypes/e2-micro",
		Tags:            &compute.Tags{Items: []string{"rt-web", "rt-db"}},
		ServiceAccounts: []*compute.ServiceAccount{{Email: s64Account, Scopes: []string{"https://www.googleapis.com/auth/cloud-platform"}}},
		NetworkInterfaces: []*compute.NetworkInterface{{
			Subnetwork: "projects/" + gcpProject + "/regions/" + gcpRegion + "/subnetworks/" + s64Subnet,
		}},
		Disks: []*compute.AttachedDisk{{
			Boot: true, AutoDelete: true,
			InitializeParams: &compute.AttachedDiskInitializeParams{SourceImage: "projects/debian-cloud/global/images/family/debian-12"},
		}},
	}).Context(ctx).Do(); err != nil {
		return nil, err
	}

	return servetest.Ref{"network": s64Network, "subnet": s64Subnet, "vm": s64VM}, nil
}

// networkWant is what networkCreate wrote, as networkRead reports it.
func networkWant() servetest.Observed {
	return servetest.Observed{
		"network.name":                      `"rt-network"`,
		"network.routingConfig.routingMode": `"REGIONAL"`,
		"subnet.ipCidrRange":                `"10.64.0.0/24"`,
		"subnet.name":                       `"rt-subnet"`,
		"vm.network":                        s64Network,
		"vm.subnetwork":                     s64Subnet,
		"vm.networkIP":                      "10.64.0.2",
		"vm.tags":                           "[rt-web rt-db]",
		"vm.serviceAccounts":                s64Account + " [https://www.googleapis.com/auth/cloud-platform]",
	}
}

func networkRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := compute.NewService(ctx, gcpOpts(e.Inst, "/compute/v1/")...)
	if err != nil {
		return nil, err
	}

	n, err := svc.Networks.Get(gcpProject, r["network"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	s, err := svc.Subnetworks.Get(gcpProject, gcpRegion, r["subnet"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}
	if err := observe(obs, "network", n); err != nil {
		return nil, err
	}

	if err := observe(obs, "subnet", s); err != nil {
		return nil, err
	}

	vm, err := svc.Instances.Get(gcpProject, gcpZone, r["vm"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	if len(vm.NetworkInterfaces) != 1 || len(vm.ServiceAccounts) != 1 || vm.Tags == nil {
		return nil, fmt.Errorf("%w: instance %s has %d interfaces, %d service accounts and tags %v",
			errMismatch, vm.Name, len(vm.NetworkInterfaces), len(vm.ServiceAccounts), vm.Tags)
	}

	nic, account := vm.NetworkInterfaces[0], vm.ServiceAccounts[0]
	obs["vm.network"], obs["vm.subnetwork"], obs["vm.networkIP"] = path.Base(nic.Network), path.Base(nic.Subnetwork), nic.NetworkIP
	obs["vm.tags"], obs["vm.serviceAccounts"] = fmt.Sprint(vm.Tags.Items), fmt.Sprint(account.Email, " ", account.Scopes)

	return obs, nil
}

const defaultNetProject = "rt-default-net"

// defaultNetCreate creates a project, which gets its default network, and
// deletes one of the network's firewall rules: a restore brings back three.
func defaultNetCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, defaultNetProject); err != nil {
		return nil, err
	}

	svc, err := compute.NewService(ctx, gcpOpts(e.Inst, "/compute/v1/")...)
	if err != nil {
		return nil, err
	}

	_, err = svc.Firewalls.Delete(defaultNetProject, "default-allow-rdp").Context(ctx).Do()

	return servetest.Ref{}, err
}

func defaultNetWant() servetest.Observed {
	return servetest.Observed{
		"networks":                 "[default]",
		"subnet.name":              `"default"`,
		"subnet.ipCidrRange":       `"10.128.0.0/20"`,
		"firewalls":                "[default-allow-icmp default-allow-internal default-allow-ssh]",
		"default-allow-ssh":        "65534 [0.0.0.0/0] tcp [22]",
		"default-allow-internal":   "65534 [10.128.0.0/9] tcp [0-65535]",
		"network.autoSubnetworks":  "true",
		"network.creationTimeZero": "false",
	}
}

func defaultNetRead(ctx context.Context, e *servetest.Env, _ servetest.Ref) (servetest.Observed, error) {
	svc, err := compute.NewService(ctx, gcpOpts(e.Inst, "/compute/v1/")...)
	if err != nil {
		return nil, err
	}

	nets, err := svc.Networks.List(defaultNetProject).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	names := []string{}
	obs := servetest.Observed{}

	for _, n := range nets.Items {
		names = append(names, n.Name)
		obs["network.autoSubnetworks"] = fmt.Sprint(n.AutoCreateSubnetworks)
		obs["network.creationTimeZero"] = fmt.Sprint(n.CreationTimestamp == "")
		obs["network.id"] = fmt.Sprint(n.Id)
	}

	obs["networks"] = fmt.Sprint(names)

	subnet, err := svc.Subnetworks.Get(defaultNetProject, "us-central1", "default").Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	if err := observe(obs, "subnet", subnet); err != nil {
		return nil, err
	}

	rules, err := svc.Firewalls.List(defaultNetProject).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	names = names[:0]

	for _, f := range rules.Items {
		names = append(names, f.Name)

		if len(f.Allowed) > 0 {
			obs[f.Name] = fmt.Sprint(f.Priority, " ", f.SourceRanges, " ", f.Allowed[0].IPProtocol, " ", f.Allowed[0].Ports)
		}
	}

	slices.Sort(names)
	obs["firewalls"] = fmt.Sprint(names)

	return obs, nil
}

const firewallRow = "rt-firewall"

// firewallCreate inserts a rule with every kind of field on the default network
// and patches it.
func firewallCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, firewallRow); err != nil {
		return nil, err
	}

	svc, err := compute.NewService(ctx, gcpOpts(e.Inst, "/compute/v1/")...)
	if err != nil {
		return nil, err
	}

	_, err = svc.Firewalls.Insert(firewallRow, &compute.Firewall{
		Name: firewallRow, Description: "round trip", Priority: 700, SourceTags: []string{"web"}, TargetTags: []string{"db"},
		Allowed:   []*compute.FirewallAllowed{{IPProtocol: "tcp", Ports: []string{"5432", "8000-8080"}}},
		LogConfig: &compute.FirewallLogConfig{Enable: true, Metadata: "INCLUDE_ALL_METADATA"},
	}).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	_, err = svc.Firewalls.Patch(firewallRow, firewallRow, &compute.Firewall{Disabled: true}).Context(ctx).Do()

	return servetest.Ref{}, err
}

func firewallWant() servetest.Observed {
	return servetest.Observed{
		"firewall.name":                 `"rt-firewall"`,
		"firewall.description":          `"round trip"`,
		"firewall.priority":             "700",
		"firewall.direction":            `"INGRESS"`,
		"firewall.disabled":             "true",
		"firewall.sourceTags.0":         `"web"`,
		"firewall.targetTags.0":         `"db"`,
		"firewall.allowed.0.IPProtocol": `"tcp"`,
		"firewall.allowed.0.ports.0":    `"5432"`,
		"firewall.allowed.0.ports.1":    `"8000-8080"`,
		"firewall.logConfig.enable":     "true",
		"firewall.logConfig.metadata":   `"INCLUDE_ALL_METADATA"`,
	}
}

func firewallRead(ctx context.Context, e *servetest.Env, _ servetest.Ref) (servetest.Observed, error) {
	svc, err := compute.NewService(ctx, gcpOpts(e.Inst, "/compute/v1/")...)
	if err != nil {
		return nil, err
	}

	rule, err := svc.Firewalls.Get(firewallRow, firewallRow).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}

	return obs, observe(obs, "firewall", rule)
}

const (
	vpcRowNetA  = "rt-peer-a"
	vpcRowNetB  = "rt-peer-b"
	vpcRowRange = "rt-psa"
)

// vpcPeeringCreate peers two networks both ways, patches a subnetwork under
// its fingerprint and reserves a VPC_PEERING range: the state the provider
// writes for networks.addPeering, subnetworks.patch and the range pick.
func vpcPeeringCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	svc, err := compute.NewService(ctx, gcpOpts(e.Inst, "/compute/v1/")...)
	if err != nil {
		return nil, err
	}

	for i, name := range []string{vpcRowNetA, vpcRowNetB} {
		if _, err := svc.Networks.Insert(gcpProject, &compute.Network{
			Name: name, AutoCreateSubnetworks: false, ForceSendFields: []string{"AutoCreateSubnetworks"},
		}).Context(ctx).Do(); err != nil {
			return nil, err
		}

		if _, err := svc.Subnetworks.Insert(gcpProject, gcpRegion, &compute.Subnetwork{
			Name: name, Network: "global/networks/" + name, IpCidrRange: fmt.Sprintf("10.%d.0.0/24", 65+i),
		}).Context(ctx).Do(); err != nil {
			return nil, err
		}
	}

	for _, p := range [][2]string{{vpcRowNetA, vpcRowNetB}, {vpcRowNetB, vpcRowNetA}} {
		if _, err := svc.Networks.AddPeering(gcpProject, p[0], &compute.NetworksAddPeeringRequest{
			NetworkPeering: &compute.NetworkPeering{
				Name: p[0] + "-to-" + p[1], Network: "global/networks/" + p[1], ExchangeSubnetRoutes: true,
			},
		}).Context(ctx).Do(); err != nil {
			return nil, err
		}
	}

	sub, err := svc.Subnetworks.Get(gcpProject, gcpRegion, vpcRowNetA).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	if _, err := svc.Subnetworks.Patch(gcpProject, gcpRegion, vpcRowNetA, &compute.Subnetwork{
		Description: "patched", Fingerprint: sub.Fingerprint,
	}).Context(ctx).Do(); err != nil {
		return nil, err
	}

	if _, err := svc.GlobalAddresses.Insert(gcpProject, &compute.Address{
		Name: vpcRowRange, Purpose: "VPC_PEERING", AddressType: "INTERNAL", PrefixLength: 20,
		Network: "global/networks/" + vpcRowNetA,
	}).Context(ctx).Do(); err != nil {
		return nil, err
	}

	return servetest.Ref{"network": vpcRowNetA, "range": vpcRowRange}, nil
}

func vpcPeeringWant() servetest.Observed {
	return servetest.Observed{
		"network.name": `"rt-peer-a"`,
		"network.peerings.0.exchangeSubnetRoutes": "true",
		"network.peerings.0.name":                 `"rt-peer-a-to-rt-peer-b"`,
		"network.peerings.0.state":                `"ACTIVE"`,
		"range.name":                              `"rt-psa"`,
		"range.prefixLength":                      "20",
		"range.purpose":                           `"VPC_PEERING"`,
		"subnet.description":                      `"patched"`,
		"subnet.ipCidrRange":                      `"10.65.0.0/24"`,
	}
}

func vpcPeeringRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := compute.NewService(ctx, gcpOpts(e.Inst, "/compute/v1/")...)
	if err != nil {
		return nil, err
	}

	n, err := svc.Networks.Get(gcpProject, r["network"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	s, err := svc.Subnetworks.Get(gcpProject, gcpRegion, r["network"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	a, err := svc.GlobalAddresses.Get(gcpProject, r["range"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}
	for prefix, v := range map[string]any{"network": n, "subnet": s, "range": a} {
		if err := observe(obs, prefix, v); err != nil {
			return nil, err
		}
	}

	return obs, nil
}

const s75Parent = "projects/" + gcpProject + "/locations/" + gcpRegion

func gkeOpCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	svc, err := container.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	op, err := svc.Projects.Locations.Clusters.Create(s75Parent, &container.CreateClusterRequest{
		Cluster: &container.Cluster{Name: "rt-gke", InitialNodeCount: 1},
	}).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"operation": s75Parent + "/operations/" + op.Name}, nil
}

// gkeOpWant is what gkeOpCreate wrote, as gkeOpRead reports it.
func gkeOpWant() servetest.Observed {
	return servetest.Observed{
		"operation.location":      `"us-central1"`,
		"operation.operationType": `"CREATE_CLUSTER"`,
	}
}

func gkeOpRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := container.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	op, err := svc.Projects.Locations.Operations.Get(r["operation"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}

	return obs, observe(obs, "operation", op)
}

const (
	s73Instance  = "rt-sql-op"
	s103Instance = "rt-sql-names"
	// s103Restarts is more operations than the rows of a server make before the
	// round trip, so a counter that starts over reaches the old names.
	s103Restarts = 40
)

// sqlPostgres is the smallest instance the operation rows insert.
func sqlPostgres(name string) *sqladmin.DatabaseInstance {
	return &sqladmin.DatabaseInstance{
		Name: name, DatabaseVersion: "POSTGRES_15", Region: gcpRegion, Settings: &sqladmin.Settings{Tier: "db-f1-micro"},
	}
}

const (
	s74Network = "rt-op-net"
	s106Disk   = "rt-op-disk"
	// s106Zone is a zone no other row uses, so the aggregated list holds only
	// what this row made there.
	s106Zone = "europe-west4-b"
)

func computeService(ctx context.Context, e *servetest.Env) (*compute.Service, error) {
	return compute.NewService(ctx, gcpOpts(e.Inst, "/compute/v1/")...)
}

// computeOpCreate inserts a network and keeps the name of its global operation.
func computeOpCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	svc, err := computeService(ctx, e)
	if err != nil {
		return nil, err
	}

	op, err := svc.Networks.Insert(gcpProject, &compute.Network{
		Name: s74Network, AutoCreateSubnetworks: false, ForceSendFields: []string{"AutoCreateSubnetworks"},
	}).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"operation": op.Name}, nil
}

// computeOpWant is what computeOpCreate wrote, as computeOpRead reports it.
func computeOpWant() servetest.Observed {
	return servetest.Observed{"operation": "insert DONE networks/rt-op-net"}
}

func computeOpRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := computeService(ctx, e)
	if err != nil {
		return nil, err
	}

	op, err := svc.GlobalOperations.Get(gcpProject, r["operation"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	return servetest.Observed{
		"operation": computeOpLine(op), "operation.id": strconv.FormatUint(op.Id, 10), "operation.insertTime": op.InsertTime,
	}, nil
}

// computeOpLine is the operation's type, status and target.
func computeOpLine(op *compute.Operation) string {
	target := strings.Split(op.TargetLink, "/")

	return op.OperationType + " " + op.Status + " " + strings.Join(target[max(0, len(target)-2):], "/")
}

// zoneOpCreate inserts a disk and keeps the name of its zone operation.
func zoneOpCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	svc, err := computeService(ctx, e)
	if err != nil {
		return nil, err
	}

	op, err := svc.Disks.Insert(gcpProject, s106Zone, &compute.Disk{Name: s106Disk, SizeGb: 10}).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"operation": op.Name}, nil
}

// zoneOpWant is what zoneOpCreate wrote, as zoneOpRead reports it.
func zoneOpWant() servetest.Observed {
	return servetest.Observed{"operation": "insert DONE disks/rt-op-disk", "aggregated": "insert DONE disks/rt-op-disk"}
}

// zoneOpRead gets the operation in its zone and finds it in the aggregated list.
func zoneOpRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := computeService(ctx, e)
	if err != nil {
		return nil, err
	}

	op, err := svc.ZoneOperations.Get(gcpProject, s106Zone, r["operation"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	list, err := svc.GlobalOperations.AggregatedList(gcpProject).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	var listed []string
	for _, o := range list.Items["zones/"+s106Zone].Operations {
		listed = append(listed, computeOpLine(o))
	}

	return servetest.Observed{"operation": computeOpLine(op), "aggregated": strings.Join(listed, ", ")}, nil
}

// sqlOpCreate inserts an instance and keeps the name of its operation.
func sqlOpCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	svc, err := sqladmin.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	op, err := svc.Instances.Insert(gcpProject, sqlPostgres(s73Instance)).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"operation": op.Name}, nil
}

// sqlOpWant is what sqlOpCreate wrote, as sqlOpRead reports it.
func sqlOpWant() servetest.Observed {
	return servetest.Observed{
		"operation.operationType": `"CREATE"`,
		"operation.status":        `"DONE"`,
		"operation.targetId":      `"rt-sql-op"`,
		"operation.targetProject": `"cloudemu-local"`,
	}
}

func sqlOpRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := sqladmin.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	op, err := svc.Operations.Get(gcpProject, r["operation"]).Context(ctx).Do()
	if err != nil {
		return nil, fmt.Errorf("operation %s: %w", r["operation"], notFound(err))
	}

	obs := servetest.Observed{}

	return obs, observe(obs, "operation", op)
}

// sqlNamesCreate inserts an instance and restarts it, so two operation names
// are taken before the round trip.
func sqlNamesCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	names, err := sqlInsertAndRestart(ctx, e, s103Instance, 1)
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"operations": strings.Join(names, " ")}, nil
}

// sqlInsertAndRestart inserts the instance name, restarts s103Instance the
// given number of times and returns the names of all operations.
func sqlInsertAndRestart(ctx context.Context, e *servetest.Env, name string, restarts int) ([]string, error) {
	svc, err := sqladmin.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	insert, err := svc.Instances.Insert(gcpProject, sqlPostgres(name)).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	names := []string{insert.Name}

	for range restarts {
		restart, err := svc.Instances.Restart(gcpProject, s103Instance).Context(ctx).Do()
		if err != nil {
			return nil, err
		}

		names = append(names, restart.Name)
	}

	return names, nil
}

// sqlNamesWant is what sqlNamesCreate wrote, as sqlNamesRead reports it.
func sqlNamesWant() servetest.Observed {
	return servetest.Observed{"instance.name": `"rt-sql-names"`}
}

func sqlNamesRead(ctx context.Context, e *servetest.Env, _ servetest.Ref) (servetest.Observed, error) {
	return sqlRead(ctx, e, servetest.Ref{"instance": s103Instance})
}

// sqlNamesCheck makes the same calls again: none may answer with an operation
// name from before the round trip.
func sqlNamesCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	names, err := sqlInsertAndRestart(ctx, e, s103Instance+"-2", s103Restarts)
	if err != nil {
		return err
	}

	return namesNotReused(strings.Fields(r["operations"]), names)
}

// namesNotReused fails when one of names is also in before.
func namesNotReused(before, names []string) error {
	for _, name := range names {
		if slices.Contains(before, name) {
			return fmt.Errorf("%w: name reused: %s was an operation before the round trip", errMismatch, name)
		}
	}

	return nil
}

const s80Zone = "rt-dns-change"

// dnsChange adds the A record name to the row's zone.
func dnsChange(ctx context.Context, svc *dns.Service, name string) (*dns.Change, error) {
	return svc.Changes.Create(gcpProject, s80Zone, &dns.Change{Additions: []*dns.ResourceRecordSet{
		{Name: name + ".rt-dns-change.test.", Type: "A", Ttl: 300, Rrdatas: []string{"192.0.2.10"}},
	}}).Context(ctx).Do()
}

func dnsChangeCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	svc, err := dns.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	if _, err := svc.ManagedZones.Create(gcpProject, &dns.ManagedZone{
		Name: s80Zone, DnsName: "rt-dns-change.test.", Description: "kept", Labels: map[string]string{"env": "rt"},
	}).Context(ctx).Do(); err != nil {
		return nil, err
	}

	change, err := dnsChange(ctx, svc, "first")
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"change": change.Id}, nil
}

// dnsChangeWant is what dnsChangeCreate wrote, as dnsChangeRead reports it.
func dnsChangeWant() servetest.Observed {
	return servetest.Observed{
		"change.additions.0.name":      `"first.rt-dns-change.test."`,
		"change.additions.0.rrdatas.0": `"192.0.2.10"`,
		"change.additions.0.ttl":       "300",
		"change.additions.0.type":      `"A"`,
		"change.status":                `"done"`,
		"zone.description":             `"kept"`,
		"zone.dnsName":                 `"rt-dns-change.test."`,
		"zone.labels.env":              `"rt"`,
	}
}

func dnsChangeRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := dns.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	zone, err := svc.ManagedZones.Get(gcpProject, s80Zone).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	change, err := svc.Changes.Get(gcpProject, s80Zone, r["change"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}
	if err := observe(obs, "zone", zone); err != nil {
		return nil, err
	}

	return obs, observe(obs, "change", change)
}

// dnsChangeCheck makes another change after the round trip: its id must
// differ from the id of every change the zone already has.
func dnsChangeCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	svc, err := dns.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return err
	}

	before, err := svc.Changes.List(gcpProject, s80Zone).Context(ctx).Do()
	if err != nil {
		return err
	}

	ids := map[string]bool{r["change"]: true}
	for _, c := range before.Changes {
		ids[c.Id] = true
	}

	next, err := dnsChange(ctx, svc, "next")
	if err != nil {
		return err
	}

	if ids[next.Id] {
		return fmt.Errorf("%w: same change id %s after the round trip", errMismatch, next.Id)
	}

	return nil
}

const s79Project = "rt-crm-project"

func crmOpCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := crm.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	op, err := svc.Projects.Create(&crm.Project{ProjectId: s79Project, DisplayName: "rt crm project"}).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	if !strings.HasPrefix(op.Name, "operations/") {
		return nil, fmt.Errorf("%w: projects.create operation %q, want operations/...", errMismatch, op.Name)
	}

	return servetest.Ref{"operation": op.Name}, nil
}

// crmOpWant is what crmOpCreate wrote, as crmOpRead reports it.
func crmOpWant() servetest.Observed {
	return servetest.Observed{
		"operation.response.displayName": `"rt crm project"`,
		"operation.response.projectId":   `"rt-crm-project"`,
	}
}

func crmOpRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := crm.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	op, err := svc.Operations.Get(r["operation"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}

	return obs, observe(obs, "operation", op)
}

// projectDeletedCreate leaves a project pending deletion.
func projectDeletedCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	const project = "rt-deleted-project"

	svc, err := crm.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	if err := gcpEnsureProject(ctx, e.Inst, project); err != nil {
		return nil, err
	}

	if _, err := svc.Projects.Delete("projects/" + project).Context(ctx).Do(); err != nil {
		return nil, err
	}

	return servetest.Ref{"project": "projects/" + project}, nil
}

func projectDeletedWant() servetest.Observed {
	return servetest.Observed{"project.projectId": `"rt-deleted-project"`, "project.state": `"DELETE_REQUESTED"`}
}

func projectDeletedRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := crm.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	p, err := svc.Projects.Get(r["project"]).Context(ctx).Do()
	if httpStatusOf(err) == http.StatusForbidden { // the answer for a project that does not exist
		return nil, fmt.Errorf("%w: %w", servetest.ErrNotFound, err)
	}

	if err != nil {
		return nil, err
	}

	obs := servetest.Observed{}

	return obs, observe(obs, "project", p)
}

const lienProject = "rt-lien-project"

func lienCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := crm.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	if err := gcpEnsureProject(ctx, e.Inst, lienProject); err != nil {
		return nil, err
	}

	l, err := svc.Liens.Create(&crm.Lien{
		Parent: "projects/" + lienProject, Restrictions: []string{"resourcemanager.projects.delete"}, Reason: "rt reason", Origin: "rt origin",
	}).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"lien": l.Name}, nil
}

func lienWant() servetest.Observed {
	return servetest.Observed{
		"lien.origin":         `"rt origin"`,
		"lien.reason":         `"rt reason"`,
		"lien.restrictions.0": `"resourcemanager.projects.delete"`,
		"delete.status":       "400",
	}
}

// lienRead reads the lien and tries to delete its project, which must stay.
func lienRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := crm.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	l, err := svc.Liens.Get(r["lien"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	_, err = svc.Projects.Delete("projects/" + lienProject).Context(ctx).Do()
	obs := servetest.Observed{"delete.status": strconv.Itoa(httpStatusOf(err))}

	return obs, observe(obs, "lien", l)
}

// snOpCreate connects a network and keeps the name of the connect operation.
func snOpCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := servicenetworking.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	op, err := svc.Services.Connections.Create(snService, &servicenetworking.Connection{
		Network: "projects/" + gcpProject + "/global/networks/rt-sn-op-net", ReservedPeeringRanges: []string{"rt-sn-op-range"},
	}).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"operation": op.Name}, nil
}

func snOpWant() servetest.Observed {
	return servetest.Observed{
		"operation.done":                             "true",
		"operation.response.network":                 `"projects/cloudemu-local/global/networks/rt-sn-op-net"`,
		"operation.response.peering":                 `"servicenetworking-googleapis-com"`,
		"operation.response.reservedPeeringRanges.0": `"rt-sn-op-range"`,
		"operation.response.service":                 `"services/servicenetworking.googleapis.com"`,
	}
}

func snOpRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := servicenetworking.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	op, err := svc.Operations.Get(r["operation"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(fmt.Errorf("operation %s: %w", r["operation"], err))
	}

	obs := servetest.Observed{}

	return obs, observe(obs, "operation", op)
}

// exportOpCreate exports the project to a bucket and keeps the name of the
// export operation.
func exportOpCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := cloudasset.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	op, err := svc.V1.ExportAssets("projects/"+gcpProject, &cloudasset.ExportAssetsRequest{
		OutputConfig: &cloudasset.OutputConfig{GcsDestination: &cloudasset.GcsDestination{Uri: "gs://rt-export/assets.json"}},
	}).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"operation": op.Name}, nil
}

func exportOpWant() servetest.Observed {
	return servetest.Observed{
		"operation.done": "true",
		"operation.response.outputConfig.gcsDestination.uri":  `"gs://rt-export/assets.json"`,
		"operation.response.outputResult.gcsResult.uriList.0": `"gs://rt-export/assets.json"`,
	}
}

func exportOpRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := cloudasset.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	op, err := svc.Operations.Get(r["operation"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(fmt.Errorf("operation %s: %w", r["operation"], err))
	}

	obs := servetest.Observed{}

	return obs, observe(obs, "operation", op)
}

const (
	// s102Parent is a location no other row uses, so its list holds only what
	// this row made.
	s102Parent = "projects/" + gcpProject + "/locations/europe-west4"
	s107Parent = "projects/" + gcpProject + "/locations/" + gcpRegion
)

// runCreateService creates a Cloud Run service and returns its operation.
func runCreateService(ctx context.Context, svc *run.Service, parent, id string) (string, error) {
	op, err := svc.Projects.Locations.Services.Create(parent, &run.GoogleCloudRunV2Service{
		Description: "rt " + id, Labels: map[string]string{"env": "prod"}, Ingress: "INGRESS_TRAFFIC_INTERNAL_ONLY",
		Template: &run.GoogleCloudRunV2RevisionTemplate{
			ServiceAccount: "rt@" + gcpProject + ".iam.gserviceaccount.com", Timeout: "120s",
			Containers: []*run.GoogleCloudRunV2Container{{
				Image: "us-docker.pkg.dev/cloudrun/container/hello", Env: []*run.GoogleCloudRunV2EnvVar{{Name: "MODE", Value: "rt"}},
			}},
		},
	}).ServiceId(id).Context(ctx).Do()
	if err != nil {
		return "", err
	}

	return op.Name, nil
}

// runOpsCreate makes two Cloud Run operations and, in the same location, the
// one of a 2nd gen function. Both APIs list operations at the same v2 path, so a
// client without a service hint gets the operations of both.
func runOpsCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	svc, err := run.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	r := servetest.Ref{}

	for _, id := range []string{"rt-ops-b", "rt-ops-a"} {
		if r[id], err = runCreateService(ctx, svc, s102Parent, id); err != nil {
			return nil, err
		}
	}

	fns, err := functionsv2.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	op, err := fns.Projects.Locations.Functions.Create(s102Parent, &functionsv2.Function{
		BuildConfig: &functionsv2.BuildConfig{Runtime: "python312", EntryPoint: "hello",
			Source: &functionsv2.Source{RepoSource: &functionsv2.RepoSource{RepoName: "r"}}},
	}).FunctionId("rt-ops-fn").Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	r["function"] = op.Name

	return r, nil
}

func runOpsWant() servetest.Observed {
	return servetest.Observed{
		"function.response.name":                    `"` + s102Parent + `/functions/rt-ops-fn"`,
		"list.count":                                "3",
		"list.operations.0.response.name":           `"` + s102Parent + `/services/rt-ops-b"`,
		"list.operations.1.response.name":           `"` + s102Parent + `/services/rt-ops-a"`,
		"list.operations.2.response.name":           `"` + s102Parent + `/functions/rt-ops-fn"`,
		"operation.done":                            "true",
		"operation.response.labels.env":             `"prod"`,
		"service.description":                       `"rt rt-ops-b"`,
		"service.ingress":                           `"INGRESS_TRAFFIC_INTERNAL_ONLY"`,
		"service.labels.env":                        `"prod"`,
		"service.template.timeout":                  `"120s"`,
		"service.template.serviceAccount":           `"rt@` + gcpProject + `.iam.gserviceaccount.com"`,
		"service.template.containers.0.image":       `"us-docker.pkg.dev/cloudrun/container/hello"`,
		"service.template.containers.0.env.0.value": `"rt"`,
	}
}

func runOpsRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := run.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	service, err := svc.Projects.Locations.Services.Get(s102Parent + "/services/rt-ops-b").Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	op, err := svc.Projects.Locations.Operations.Get(r["rt-ops-b"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(fmt.Errorf("operation %s: %w", r["rt-ops-b"], err))
	}

	fns, err := functionsv2.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	fnOp, err := fns.Projects.Locations.Operations.Get(r["function"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(fmt.Errorf("operation %s: %w", r["function"], err))
	}

	list, err := svc.Projects.Locations.Operations.List(s102Parent).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	obs := servetest.Observed{"list.count": strconv.Itoa(len(list.Operations))}

	for prefix, v := range map[string]any{"service": service, "operation": op, "function": fnOp, "list": list} {
		if err := observe(obs, prefix, v); err != nil {
			return nil, err
		}
	}

	return obs, nil
}

// cancelDeleteCreate cancels one Filestore operation and deletes another,
// through the operations API every location-scoped service shares. Filestore's
// API has both methods.
func cancelDeleteCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	svc, err := file.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	r := servetest.Ref{}

	for _, id := range []string{"rt-op-canceled", "rt-op-deleted"} {
		op, err := filestoreInsert(ctx, svc, id)
		if err != nil {
			return nil, err
		}

		r[id] = op.Name
	}

	ops := svc.Projects.Locations.Operations

	if _, err := ops.Cancel(r["rt-op-canceled"], &file.CancelOperationRequest{}).Context(ctx).Do(); err != nil {
		return nil, err
	}

	_, err = ops.Delete(r["rt-op-deleted"]).Context(ctx).Do()

	return r, err
}

func locationOperations(ctx context.Context, e *servetest.Env) (*file.ProjectsLocationsOperationsService, error) {
	svc, err := file.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	return svc.Projects.Locations.Operations, nil
}

// cancelDeleteWant: the operation was finished when it was canceled, so it
// keeps its result.
func cancelDeleteWant() servetest.Observed {
	return servetest.Observed{
		"operation.done":          "true",
		"operation.response.name": strconv.Quote(filestoreParent + "/instances/rt-op-canceled"),
	}
}

func cancelDeleteRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	ops, err := locationOperations(ctx, e)
	if err != nil {
		return nil, err
	}

	op, err := ops.Get(r["rt-op-canceled"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(fmt.Errorf("operation %s: %w", r["rt-op-canceled"], err))
	}

	obs := servetest.Observed{}

	return obs, observe(obs, "operation", op)
}

// cancelDeleteCheck: the round trip does not bring back a deleted operation.
func cancelDeleteCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	ops, err := locationOperations(ctx, e)
	if err != nil {
		return err
	}

	_, err = ops.Get(r["rt-op-deleted"]).Context(ctx).Do()
	if err := notFound(err); !errors.Is(err, servetest.ErrNotFound) {
		return fmt.Errorf("%w: deleted operation: %v, want 404", errMismatch, err)
	}

	return nil
}

// apiOpCreate creates an API Gateway API and keeps its operation.
func apiOpCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	svc, err := apigateway.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	op, err := svc.Projects.Locations.Apis.Create("projects/"+gcpProject+"/locations/global", &apigateway.ApigatewayApi{
		DisplayName: "rt api", Labels: map[string]string{"env": "prod"},
	}).ApiId("rt-api").Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"operation": op.Name}, nil
}

func apiOpWant() servetest.Observed {
	const name = `"projects/` + gcpProject + `/locations/global/apis/rt-api"`

	return servetest.Observed{
		"api.displayName":                `"rt api"`,
		"api.labels.env":                 `"prod"`,
		"api.name":                       name,
		"operation.done":                 "true",
		"operation.response.displayName": `"rt api"`,
		"operation.response.labels.env":  `"prod"`,
		"operation.response.name":        name,
	}
}

func apiOpRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := apigateway.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	api, err := svc.Projects.Locations.Apis.Get("projects/" + gcpProject + "/locations/global/apis/rt-api").Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	op, err := svc.Projects.Locations.Operations.Get(r["operation"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(fmt.Errorf("operation %s: %w", r["operation"], err))
	}

	obs := servetest.Observed{}
	if err := observe(obs, "api", api); err != nil {
		return nil, err
	}

	return obs, observe(obs, "operation", op)
}

// profileOpCreate creates a Datastream connection profile and keeps its
// operation.
func profileOpCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	svc, err := datastream.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	op, err := svc.Projects.Locations.ConnectionProfiles.Create(s107Parent, &datastream.ConnectionProfile{
		DisplayName: "rt profile", Labels: map[string]string{"env": "prod"},
		GcsProfile: &datastream.GcsProfile{Bucket: "rt-bucket", RootPath: "/changes"},
	}).ConnectionProfileId("rt-profile").Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"operation": op.Name}, nil
}

func profileOpWant() servetest.Observed {
	const name = `"` + s107Parent + `/connectionProfiles/rt-profile"`

	return servetest.Observed{
		"operation.done":                       "true",
		"operation.response.displayName":       `"rt profile"`,
		"operation.response.gcsProfile.bucket": `"rt-bucket"`,
		"operation.response.labels.env":        `"prod"`,
		"operation.response.name":              name,
		"profile.displayName":                  `"rt profile"`,
		"profile.gcsProfile.bucket":            `"rt-bucket"`,
		"profile.gcsProfile.rootPath":          `"/changes"`,
		"profile.labels.env":                   `"prod"`,
		"profile.name":                         name,
	}
}

func profileOpRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := datastream.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	profile, err := svc.Projects.Locations.ConnectionProfiles.Get(s107Parent + "/connectionProfiles/rt-profile").Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	op, err := svc.Projects.Locations.Operations.Get(r["operation"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(fmt.Errorf("operation %s: %w", r["operation"], err))
	}

	obs := servetest.Observed{}
	if err := observe(obs, "profile", profile); err != nil {
		return nil, err
	}

	return obs, observe(obs, "operation", op)
}

// redisOpCreate starts a Memorystore create and keeps its operation.
func redisOpCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	svc, err := redis.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	op, err := svc.Projects.Locations.Instances.Create(s107Parent, &redis.Instance{
		Tier: "STANDARD_HA", MemorySizeGb: 5, DisplayName: "rt redis", RedisVersion: "REDIS_7_0", Labels: map[string]string{"env": "prod"},
	}).InstanceId("rt-redis").Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"operation": op.Name}, nil
}

func redisOpWant() servetest.Observed {
	const name = `"` + s107Parent + `/instances/rt-redis"`

	return servetest.Observed{
		"instance.displayName":            `"rt redis"`,
		"instance.labels.env":             `"prod"`,
		"instance.memorySizeGb":           "5",
		"instance.name":                   name,
		"instance.redisVersion":           `"REDIS_7_0"`,
		"instance.tier":                   `"STANDARD_HA"`,
		"operation.done":                  "true",
		"operation.metadata.target":       name,
		"operation.metadata.verb":         `"create"`,
		"operation.response.displayName":  `"rt redis"`,
		"operation.response.labels.env":   `"prod"`,
		"operation.response.memorySizeGb": "5",
		"operation.response.name":         name,
	}
}

func redisOpRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := redis.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	inst, err := svc.Projects.Locations.Instances.Get(s107Parent + "/instances/rt-redis").Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	op, err := svc.Projects.Locations.Operations.Get(r["operation"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(fmt.Errorf("operation %s: %w", r["operation"], err))
	}

	obs := servetest.Observed{}
	if err := observe(obs, "instance", inst); err != nil {
		return nil, err
	}

	return obs, observe(obs, "operation", op)
}

func spannerOpCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	svc, err := spanner.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	op, err := svc.Projects.Instances.Create("projects/"+gcpProject, &spanner.CreateInstanceRequest{
		InstanceId: "rt-spanner",
		Instance: &spanner.Instance{
			Config: "projects/" + gcpProject + "/instanceConfigs/regional-" + gcpRegion, DisplayName: "rt spanner", NodeCount: 1,
		},
	}).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"operation": op.Name}, nil
}

// spannerOpWant is what spannerOpCreate wrote, as spannerOpRead reports it.
func spannerOpWant() servetest.Observed {
	return servetest.Observed{
		"operation.metadata.instance.displayName": `"rt spanner"`,
		"operation.metadata.instance.nodeCount":   "1",
		"operation.response.displayName":          `"rt spanner"`,
		"operation.response.name":                 `"projects/cloudemu-local/instances/rt-spanner"`,
		"operation.response.nodeCount":            "1",
	}
}

func spannerOpRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := spanner.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	op, err := svc.Projects.Instances.Operations.Get(r["operation"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}

	return obs, observe(obs, "operation", op)
}

const (
	bigtableParent   = "projects/" + gcpProject
	s100Instance     = "rt-bt-tables"
	s100Table        = "rt-table"
	s127Instance     = "rt-bt-op"
	bigtableLocation = bigtableParent + "/locations/" + gcpZone
)

// bigtableConn dials the plaintext gRPC listener. Callers close it.
func bigtableConn(inst *servetest.Instance) (*grpc.ClientConn, error) {
	return grpc.NewClient(inst.URL[servetest.GCPGRPC], grpc.WithTransportCredentials(insecure.NewCredentials()))
}

func bigtableInstance(ctx context.Context, conn *grpc.ClientConn, id string) (*longrunningpb.Operation, error) {
	return btadminpb.NewBigtableInstanceAdminClient(conn).CreateInstance(ctx, &btadminpb.CreateInstanceRequest{
		Parent: bigtableParent, InstanceId: id,
		Instance: &btadminpb.Instance{DisplayName: "rt " + id, Type: btadminpb.Instance_PRODUCTION, Labels: map[string]string{"env": "prod"}},
		Clusters: map[string]*btadminpb.Cluster{
			id + "-c1": {Location: bigtableLocation, ServeNodes: 1, DefaultStorageType: btadminpb.StorageType_SSD},
		},
	})
}

func bigtableTableCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	conn, err := bigtableConn(e.Inst)
	if err != nil {
		return nil, err
	}

	defer conn.Close()

	if _, err := bigtableInstance(ctx, conn, s100Instance); err != nil {
		return nil, err
	}

	inst := bigtableParent + "/instances/" + s100Instance

	if _, err := btadminpb.NewBigtableTableAdminClient(conn).CreateTable(ctx, &btadminpb.CreateTableRequest{
		Parent: inst, TableId: s100Table,
		Table: &btadminpb.Table{ColumnFamilies: map[string]*btadminpb.ColumnFamily{
			"cf1": {GcRule: &btadminpb.GcRule{Rule: &btadminpb.GcRule_MaxNumVersions{MaxNumVersions: 3}}},
		}},
	}); err != nil {
		return nil, err
	}

	return servetest.Ref{"instance": inst, "table": inst + "/tables/" + s100Table}, nil
}

// bigtableTableWant is what bigtableTableCreate wrote, as bigtableTableRead reports it.
func bigtableTableWant() servetest.Observed {
	return servetest.Observed{
		"instance.displayName":                           `"rt rt-bt-tables"`,
		"instance.labels.env":                            `"prod"`,
		"table.columnFamilies.cf1.gcRule.maxNumVersions": "3",
		"table.name":                                     `"projects/cloudemu-local/instances/rt-bt-tables/tables/rt-table"`,
	}
}

func bigtableTableRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	conn, err := bigtableConn(e.Inst)
	if err != nil {
		return nil, err
	}

	defer conn.Close()

	inst, err := btadminpb.NewBigtableInstanceAdminClient(conn).GetInstance(ctx, &btadminpb.GetInstanceRequest{Name: r["instance"]})
	if err != nil {
		return nil, notFound(err)
	}

	tbl, err := btadminpb.NewBigtableTableAdminClient(conn).GetTable(ctx, &btadminpb.GetTableRequest{
		Name: r["table"], View: btadminpb.Table_FULL,
	})
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}
	if err := observeProto(obs, "instance", inst); err != nil {
		return nil, err
	}

	return obs, observeProto(obs, "table", tbl)
}

func bigtableOpCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	conn, err := bigtableConn(e.Inst)
	if err != nil {
		return nil, err
	}

	defer conn.Close()

	op, err := bigtableInstance(ctx, conn, s127Instance)
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"operation": op.GetName()}, nil
}

// bigtableOpWant is what bigtableOpCreate wrote, as bigtableOpRead reports it.
func bigtableOpWant() servetest.Observed {
	return servetest.Observed{
		"instance.displayName": `"rt rt-bt-op"`,
		"instance.labels.env":  `"prod"`,
		"instance.name":        `"projects/cloudemu-local/instances/rt-bt-op"`,
	}
}

// bigtableOpRead reads the CreateInstance operation through
// google.longrunning.Operations: done, with the instance as its response.
func bigtableOpRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	conn, err := bigtableConn(e.Inst)
	if err != nil {
		return nil, err
	}

	defer conn.Close()

	op, err := longrunningpb.NewOperationsClient(conn).GetOperation(ctx, &longrunningpb.GetOperationRequest{Name: r["operation"]})
	if err != nil {
		return nil, notFound(err)
	}

	var inst btadminpb.Instance
	if err := op.GetResponse().UnmarshalTo(&inst); err != nil {
		return nil, fmt.Errorf("%w: operation %s carries no instance: %w", errMismatch, op.GetName(), err)
	}

	obs := servetest.Observed{"operation.name": op.GetName(), "operation.done": fmt.Sprint(op.GetDone())}

	return obs, observeProto(obs, "instance", &inst)
}

const (
	s108Project = "rt-ip-project"
	s108Subnet  = "rt-ip-subnet"
	s108VM      = "rt-ip-vm"
)

// ipCreate makes a network, a subnet and an instance in project
// rt-ip-project and keeps the instance's first internal IP.
func ipCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, s108Project); err != nil {
		return nil, err
	}

	svc, err := compute.NewService(ctx, gcpOpts(e.Inst, "/compute/v1/")...)
	if err != nil {
		return nil, err
	}

	if err := ipResources(ctx, svc); err != nil {
		return nil, err
	}

	vm, err := svc.Instances.Get(s108Project, gcpZone, s108VM).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"ip": vm.NetworkInterfaces[0].NetworkIP}, nil
}

// ipWant is what ipCreate wrote, as ipRead reports it.
func ipWant() servetest.Observed {
	return servetest.Observed{
		"vm.ip":          "10.108.0.2",
		"vm.machineType": "e2-micro",
		"vm.name":        "rt-ip-vm",
		"vm.subnet":      "rt-ip-subnet",
	}
}

func ipResources(ctx context.Context, svc *compute.Service) error {
	if _, err := svc.Networks.Insert(s108Project, &compute.Network{
		Name: "rt-ip-network", AutoCreateSubnetworks: false, ForceSendFields: []string{"AutoCreateSubnetworks"},
	}).Context(ctx).Do(); err != nil {
		return err
	}

	if _, err := svc.Subnetworks.Insert(s108Project, gcpRegion, &compute.Subnetwork{
		Name: s108Subnet, Network: "projects/" + s108Project + "/global/networks/rt-ip-network", IpCidrRange: "10.108.0.0/24",
	}).Context(ctx).Do(); err != nil {
		return err
	}

	_, err := svc.Instances.Insert(s108Project, gcpZone, &compute.Instance{
		Name: s108VM, MachineType: "zones/" + gcpZone + "/machineTypes/e2-micro",
		NetworkInterfaces: []*compute.NetworkInterface{{Subnetwork: "projects/" + s108Project + "/regions/" + gcpRegion + "/subnetworks/" + s108Subnet}},
		Disks: []*compute.AttachedDisk{{
			Boot: true, AutoDelete: true,
			InitializeParams: &compute.AttachedDiskInitializeParams{SourceImage: "projects/debian-cloud/global/images/family/debian-12"},
		}},
	}).Context(ctx).Do()

	return err
}

func ipRead(ctx context.Context, e *servetest.Env, _ servetest.Ref) (servetest.Observed, error) {
	svc, err := compute.NewService(ctx, gcpOpts(e.Inst, "/compute/v1/")...)
	if err != nil {
		return nil, err
	}

	vm, err := svc.Instances.Get(s108Project, gcpZone, s108VM).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	return servetest.Observed{
		"vm.id": fmt.Sprint(vm.Id), "vm.ip": vm.NetworkInterfaces[0].NetworkIP, "vm.created": vm.CreationTimestamp, "vm.status": vm.Status,
		"vm.name": vm.Name, "vm.machineType": path.Base(vm.MachineType), "vm.subnet": path.Base(vm.NetworkInterfaces[0].Subnetwork),
	}, nil
}

// ipCheck resets the server and builds the same network, subnet and
// instance again: the instance gets the same first IP, because a reset
// starts the address allocator over (A11).
func ipCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	if err := e.Inst.Admin().Reset(ctx); err != nil {
		return err
	}

	again, err := ipCreate(ctx, e)
	if err != nil {
		return err
	}

	if again["ip"] != r["ip"] {
		return fmt.Errorf("%w: first IP after a reset %s, want %s", errMismatch, again["ip"], r["ip"])
	}

	return nil
}

const (
	c10Network = "rt-ipr-network"
	c10Subnet  = "rt-ipr-subnet"
	c10CIDR    = "10.109.0.0/24"
	c10First   = "rt-ipr-vm-1"
	c10Second  = "rt-ipr-vm-2"
	c10Address = "rt-ipr-first-ip"
)

func c10SubnetLink() string {
	return "projects/" + gcpProject + "/regions/" + gcpRegion + "/subnetworks/" + c10Subnet
}

// c10Instance inserts an e2-micro instance in the row's subnet and returns
// its internal IP.
func c10Instance(ctx context.Context, svc *compute.Service, name string) (string, error) {
	if _, err := svc.Instances.Insert(gcpProject, gcpZone, &compute.Instance{
		Name: name, MachineType: "zones/" + gcpZone + "/machineTypes/e2-micro",
		NetworkInterfaces: []*compute.NetworkInterface{{Subnetwork: c10SubnetLink()}},
		Disks: []*compute.AttachedDisk{{
			Boot: true, AutoDelete: true,
			InitializeParams: &compute.AttachedDiskInitializeParams{SourceImage: "projects/debian-cloud/global/images/family/debian-12"},
		}},
	}).Context(ctx).Do(); err != nil {
		return "", err
	}

	vm, err := svc.Instances.Get(gcpProject, gcpZone, name).Context(ctx).Do()
	if err != nil {
		return "", err
	}

	return vm.NetworkInterfaces[0].NetworkIP, nil
}

// ipRestoreCreate makes a network, a subnet and one instance, which takes
// the subnet's first host IP.
func ipRestoreCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	svc, err := compute.NewService(ctx, gcpOpts(e.Inst, "/compute/v1/")...)
	if err != nil {
		return nil, err
	}

	if _, err := svc.Networks.Insert(gcpProject, &compute.Network{
		Name: c10Network, AutoCreateSubnetworks: false, ForceSendFields: []string{"AutoCreateSubnetworks"},
	}).Context(ctx).Do(); err != nil {
		return nil, err
	}

	if _, err := svc.Subnetworks.Insert(gcpProject, gcpRegion, &compute.Subnetwork{
		Name: c10Subnet, Network: "projects/" + gcpProject + "/global/networks/" + c10Network, IpCidrRange: c10CIDR,
	}).Context(ctx).Do(); err != nil {
		return nil, err
	}

	ip, err := c10Instance(ctx, svc, c10First)
	if err != nil {
		return nil, err
	}

	if want := ipalloc.GCP.FirstFree(c10CIDR, nil); ip != want {
		return nil, fmt.Errorf("%w: first instance got %s, want the first host IP %s", errMismatch, ip, want)
	}

	return servetest.Ref{"ip": ip}, nil
}

// ipRestoreWant is what ipRestoreCreate wrote, as ipRestoreRead reports it.
func ipRestoreWant() servetest.Observed {
	return servetest.Observed{
		"vm.ip":          "10.109.0.2",
		"vm.machineType": "e2-micro",
		"vm.name":        "rt-ipr-vm-1",
		"vm.subnet":      "rt-ipr-subnet",
	}
}

func ipRestoreRead(ctx context.Context, e *servetest.Env, _ servetest.Ref) (servetest.Observed, error) {
	svc, err := compute.NewService(ctx, gcpOpts(e.Inst, "/compute/v1/")...)
	if err != nil {
		return nil, err
	}

	vm, err := svc.Instances.Get(gcpProject, gcpZone, c10First).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	return servetest.Observed{
		"vm.id": fmt.Sprint(vm.Id), "vm.ip": vm.NetworkInterfaces[0].NetworkIP,
		"vm.name": vm.Name, "vm.machineType": path.Base(vm.MachineType), "vm.subnet": path.Base(vm.NetworkInterfaces[0].Subnetwork),
	}, nil
}

// ipRestoreCheck runs after the round trip: a second instance in the subnet
// gets the next IP, not the first one again, and one asking for the first IP is
// refused because the restored instance holds it. Reserving that IP promotes it:
// the address is in use by the restored instance.
func ipRestoreCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	svc, err := compute.NewService(ctx, gcpOpts(e.Inst, "/compute/v1/")...)
	if err != nil {
		return err
	}

	ip, err := c10Instance(ctx, svc, c10Second)
	if err != nil {
		return err
	}

	next, err := netip.ParseAddr(r["ip"])
	if err != nil {
		return err
	}

	if ip != next.Next().String() {
		return fmt.Errorf("%w: second instance after the round trip got %s, want %s", errMismatch, ip, next.Next())
	}

	_, err = svc.Instances.Insert(gcpProject, gcpZone, &compute.Instance{
		Name: c10First + "-same-ip", MachineType: "zones/" + gcpZone + "/machineTypes/e2-micro",
		NetworkInterfaces: []*compute.NetworkInterface{{Subnetwork: c10SubnetLink(), NetworkIP: r["ip"]}},
	}).Context(ctx).Do()

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != http.StatusBadRequest || !strings.Contains(gerr.Message, "already being used") {
		return fmt.Errorf("%w: instance with the restored instance's IP %s: %v, want 400 already being used", errMismatch, r["ip"], err)
	}

	if _, err := svc.Addresses.Insert(gcpProject, gcpRegion, &compute.Address{
		Name: c10Address, AddressType: "INTERNAL", Subnetwork: c10SubnetLink(), Address: r["ip"],
	}).Context(ctx).Do(); err != nil {
		return err
	}

	addr, err := svc.Addresses.Get(gcpProject, gcpRegion, c10Address).Context(ctx).Do()
	if err != nil {
		return err
	}

	if addr.Status != "IN_USE" || len(addr.Users) != 1 || path.Base(addr.Users[0]) != c10First {
		return fmt.Errorf("%w: address on %s is %s, used by %v, want IN_USE by %s", errMismatch, r["ip"], addr.Status, addr.Users, c10First)
	}

	return nil
}

const (
	snService   = "services/servicenetworking.googleapis.com"
	billingSeed = "billingAccounts/012345-567890-ABCDEF"
)

func filestoreCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	svc, err := file.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	if _, err := filestoreInsert(ctx, svc, "rt-nfs"); err != nil {
		return nil, err
	}

	return servetest.Ref{"name": filestoreParent + "/instances/rt-nfs"}, nil
}

const filestoreParent = "projects/" + gcpProject + "/locations/" + gcpRegion

func filestoreInsert(ctx context.Context, svc *file.Service, id string) (*file.Operation, error) {
	return svc.Projects.Locations.Instances.Create(filestoreParent, &file.Instance{
		Tier: "BASIC_HDD", Description: "kept", Labels: map[string]string{"env": "rt"},
		FileShares: []*file.FileShareConfig{{Name: "share1", CapacityGb: 1024}},
		Networks:   []*file.NetworkConfig{{Network: "default", Modes: []string{"MODE_IPV4"}}},
	}).InstanceId(id).Context(ctx).Do()
}

// filestoreWant is what filestoreCreate wrote, as filestoreRead reports it.
func filestoreWant() servetest.Observed {
	return servetest.Observed{
		"instance.description":             `"kept"`,
		"instance.fileShares.0.capacityGb": `"1024"`,
		"instance.fileShares.0.name":       `"share1"`,
		"instance.labels.env":              `"rt"`,
		"instance.networks.0.modes.0":      `"MODE_IPV4"`,
		"instance.networks.0.network":      `"default"`,
		"instance.tier":                    `"BASIC_HDD"`,
	}
}

func filestoreRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := file.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	got, err := svc.Projects.Locations.Instances.Get(r["name"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}

	return obs, observe(obs, "instance", got)
}

func filestoreOpCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	svc, err := file.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	op, err := filestoreInsert(ctx, svc, "rt-nfs-op")
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"operation": op.Name}, nil
}

// filestoreOpWant is what filestoreOpCreate wrote, as filestoreOpRead reports it.
func filestoreOpWant() servetest.Observed {
	name := strconv.Quote(filestoreParent + "/instances/rt-nfs-op")

	return servetest.Observed{
		"operation.done":            `true`,
		"operation.metadata.target": name,
		"operation.metadata.verb":   `"create"`,
		"operation.response.name":   name,
		"operation.response.tier":   `"BASIC_HDD"`,
	}
}

func filestoreOpRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := file.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	op, err := svc.Projects.Locations.Operations.Get(r["operation"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(fmt.Errorf("operation %w", err))
	}

	obs := servetest.Observed{}

	return obs, observe(obs, "operation", op)
}

func billingCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	cb, err := cloudbilling.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	acct, err := cb.BillingAccounts.Create(&cloudbilling.BillingAccount{
		DisplayName: "rt-sub", MasterBillingAccount: billingSeed, CurrencyCode: "USD",
	}).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	bb, err := billingbudgets.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	budget, err := bb.BillingAccounts.Budgets.Create(acct.Name, &billingbudgets.GoogleCloudBillingBudgetsV1Budget{
		DisplayName: "rt-budget",
		Amount: &billingbudgets.GoogleCloudBillingBudgetsV1BudgetAmount{
			SpecifiedAmount: &billingbudgets.GoogleTypeMoney{CurrencyCode: "USD", Units: 100},
		},
		ThresholdRules: []*billingbudgets.GoogleCloudBillingBudgetsV1ThresholdRule{{ThresholdPercent: 0.5}},
	}).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	project := "projects/" + gcpProject
	if _, err := cb.Projects.UpdateBillingInfo(project, &cloudbilling.ProjectBillingInfo{
		BillingAccountName: acct.Name,
	}).Context(ctx).Do(); err != nil {
		return nil, err
	}

	return servetest.Ref{"account": acct.Name, "budget": budget.Name, "project": project}, nil
}

// billingWant is what billingCreate wrote, as billingRead reports it.
func billingWant() servetest.Observed {
	return servetest.Observed{
		"account.displayName":                        `"rt-sub"`,
		"account.masterBillingAccount":               `"billingAccounts/012345-567890-ABCDEF"`,
		"billingInfo.projectId":                      `"cloudemu-local"`,
		"budget.amount.specifiedAmount.currencyCode": `"USD"`,
		"budget.amount.specifiedAmount.units":        `"100"`,
		"budget.displayName":                         `"rt-budget"`,
		"budget.thresholdRules.0.thresholdPercent":   "0.5",
	}
}

// billingRead reads the sub-account, its budget and the project link. The
// account answers 404 once it is gone; a project without a link still reads
// 200 with billing disabled, so its fields are compared, not its status.
func billingRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	cb, err := cloudbilling.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	acct, err := cb.BillingAccounts.Get(r["account"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}
	if err := observe(obs, "account", acct); err != nil {
		return nil, err
	}

	bb, err := billingbudgets.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	budget, err := bb.BillingAccounts.Budgets.Get(r["budget"]).Context(ctx).Do()
	if err != nil {
		return nil, fmt.Errorf("budget: %w", err)
	}

	if err := observe(obs, "budget", budget); err != nil {
		return nil, err
	}

	info, err := cb.Projects.GetBillingInfo(r["project"]).Context(ctx).Do()
	if err != nil {
		return nil, fmt.Errorf("billing info: %w", err)
	}

	return obs, observe(obs, "billingInfo", info)
}

func snConnectionCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := servicenetworking.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	network := "projects/" + gcpProject + "/global/networks/rt-sn-net"
	if _, err := svc.Services.Connections.Create(snService, &servicenetworking.Connection{
		Network: network, ReservedPeeringRanges: []string{"rt-sn-range"},
	}).Context(ctx).Do(); err != nil {
		return nil, err
	}

	return servetest.Ref{"network": network}, nil
}

// snConnectionWant is what snConnectionCreate wrote, as snConnectionRead reports it.
func snConnectionWant() servetest.Observed {
	return servetest.Observed{
		"connection.network":                 `"projects/cloudemu-local/global/networks/rt-sn-net"`,
		"connection.reservedPeeringRanges.0": `"rt-sn-range"`,
		"connection.service":                 `"services/servicenetworking.googleapis.com"`,
		"count":                              "1",
	}
}

func snConnectionRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := servicenetworking.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	list, err := svc.Services.Connections.List(snService).Network(r["network"]).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	if len(list.Connections) == 0 {
		return nil, fmt.Errorf("%w: no connection on %s", servetest.ErrNotFound, r["network"])
	}

	obs := servetest.Observed{"count": fmt.Sprint(len(list.Connections))}

	return obs, observe(obs, "connection", list.Connections[0])
}

// suCreate enables a service that a new project has disabled, and disables one
// that it has enabled.
func suCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := serviceusage.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	ref := servetest.Ref{
		"enabled":  "projects/" + gcpProject + "/services/dataflow.googleapis.com",
		"disabled": "projects/" + gcpProject + "/services/composer.googleapis.com",
	}

	if _, err := svc.Services.Enable(ref["enabled"], &serviceusage.EnableServiceRequest{}).Context(ctx).Do(); err != nil {
		return nil, err
	}

	_, err = svc.Services.Disable(ref["disabled"], &serviceusage.DisableServiceRequest{}).Context(ctx).Do()

	return ref, err
}

func suWant() servetest.Observed {
	return servetest.Observed{
		"enabled.state":  `"ENABLED"`,
		"disabled.state": `"DISABLED"`,
	}
}

func suRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := serviceusage.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	obs := servetest.Observed{}

	for key, name := range map[string]string{"enabled": r["enabled"], "disabled": r["disabled"]} {
		s, err := svc.Services.Get(name).Context(ctx).Do()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}

		// Every service always reads: one that lost its state is in the default one.
		if key == "enabled" && s.State != "ENABLED" {
			return nil, fmt.Errorf("%w: %s is %s", servetest.ErrNotFound, name, s.State)
		}

		if err := observe(obs, key, s); err != nil {
			return nil, err
		}
	}

	return obs, nil
}

// suOpCreate enables a service and keeps the name of the operation.
func suOpCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := serviceusage.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	op, err := svc.Services.Enable("projects/"+gcpProject+"/services/iap.googleapis.com", &serviceusage.EnableServiceRequest{}).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"operation": op.Name}, nil
}

func suOpWant() servetest.Observed {
	return servetest.Observed{
		"operation.done":                         "true",
		"operation.response.service.config.name": `"iap.googleapis.com"`,
		"operation.response.service.state":       `"ENABLED"`,
	}
}

func suOpRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := serviceusage.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	op, err := svc.Operations.Get(r["operation"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(fmt.Errorf("operation %s: %w", r["operation"], err))
	}

	obs := servetest.Observed{}

	return obs, observe(obs, "operation", op)
}

func assetFeedCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := cloudasset.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	parent := "projects/" + gcpProject

	f, err := svc.Feeds.Create(parent, &cloudasset.CreateFeedRequest{FeedId: "rt-feed", Feed: &cloudasset.Feed{
		AssetTypes: []string{"storage.googleapis.com/Bucket"}, ContentType: "RESOURCE",
		FeedOutputConfig: &cloudasset.FeedOutputConfig{
			PubsubDestination: &cloudasset.PubsubDestination{Topic: parent + "/topics/rt-feed-topic"},
		},
	}}).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"name": f.Name}, nil
}

// assetFeedWant is what assetFeedCreate wrote, as assetFeedRead reports it.
func assetFeedWant() servetest.Observed {
	return servetest.Observed{
		"feed.assetTypes.0": `"storage.googleapis.com/Bucket"`,
		"feed.contentType":  `"RESOURCE"`,
		"feed.feedOutputConfig.pubsubDestination.topic": `"projects/cloudemu-local/topics/rt-feed-topic"`,
		"feed.name": `"projects/cloudemu-local/feeds/rt-feed"`,
	}
}

func assetFeedRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := cloudasset.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	f, err := svc.Feeds.Get(r["name"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}

	return obs, observe(obs, "feed", f)
}

const (
	s70Parent   = "projects/" + gcpProject + "/locations/" + gcpRegion
	s70Deployed = s70Parent + "/functions/rt-upload-first"
	s70Empty    = s70Parent + "/functions/rt-upload-empty"
	s70Uploaded = s70Parent + "/functions/rt-upload-before"
	s70Zip      = "source zip kept across the round trip"
)

const gen2Name = s70Parent + "/functions/rt-gen2"

func gen2Client(ctx context.Context, e *servetest.Env) (*functionsv2.ProjectsLocationsFunctionsService, error) {
	svc, err := functionsv2.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	return svc.Projects.Locations.Functions, nil
}

func gen2Create(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	fns, err := gen2Client(ctx, e)
	if err != nil {
		return nil, err
	}

	op, err := fns.Create(s70Parent, &functionsv2.Function{
		Labels: map[string]string{"env": "prod"},
		BuildConfig: &functionsv2.BuildConfig{Runtime: "python312", EntryPoint: "hello",
			Source: &functionsv2.Source{RepoSource: &functionsv2.RepoSource{RepoName: "r"}}},
		ServiceConfig: &functionsv2.ServiceConfig{EnvironmentVariables: map[string]string{"MODE": "live"}},
	}).FunctionId(path.Base(gen2Name)).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	if !op.Done || op.Error != nil {
		return nil, fmt.Errorf("%w: create %s: done %v, error %+v", errStatus, gen2Name, op.Done, op.Error)
	}

	fn, err := fns.Get(gen2Name).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"revision": fn.ServiceConfig.Revision, "uri": fn.ServiceConfig.Uri}, nil
}

// gen2Want is what gen2Create set. The round trip also compares the generated
// fields gen2Read reports: the uri, the revision, the build and the times.
func gen2Want() servetest.Observed {
	return servetest.Observed{
		"function.buildConfig.entryPoint":                  `"hello"`,
		"function.buildConfig.runtime":                     `"python312"`,
		"function.labels.env":                              `"prod"`,
		"function.name":                                    `"` + gen2Name + `"`,
		"function.serviceConfig.environmentVariables.MODE": `"live"`,
		"function.state":                                   `"ACTIVE"`,
	}
}

func gen2Read(ctx context.Context, e *servetest.Env, _ servetest.Ref) (servetest.Observed, error) {
	fns, err := gen2Client(ctx, e)
	if err != nil {
		return nil, err
	}

	fn, err := fns.Get(gen2Name).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}

	return obs, observe(obs, "function", fn)
}

// gen2Check patches the function after the round trip: that deploys a new
// revision of the same service.
func gen2Check(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	fns, err := gen2Client(ctx, e)
	if err != nil {
		return err
	}

	if _, err := fns.Patch(gen2Name, &functionsv2.Function{Description: "patched"}).UpdateMask("description").Context(ctx).Do(); err != nil {
		return fmt.Errorf("patch after the round trip: %w", err)
	}

	fn, err := fns.Get(gen2Name).Context(ctx).Do()
	if err != nil {
		return err
	}

	if sc := fn.ServiceConfig; fn.Description != "patched" || sc.Revision == r["revision"] || sc.Uri != r["uri"] {
		return fmt.Errorf("%w: patched function %q has revision %s at %s, want another one than %s at %s",
			errMismatch, fn.Description, sc.Revision, sc.Uri, r["revision"], r["uri"])
	}

	return nil
}

func functionsClient(ctx context.Context, e *servetest.Env) (*cloudfunctions.ProjectsLocationsFunctionsService, error) {
	svc, err := cloudfunctions.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	return svc.Projects.Locations.Functions, nil
}

// uploadURLCreate deploys one function from an upload URL and leaves two
// deploys half done: one URL with no zip yet and one with its zip uploaded.
func uploadURLCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	fns, err := functionsClient(ctx, e)
	if err != nil {
		return nil, err
	}

	r := servetest.Ref{}

	for _, key := range []string{"deployed", "uploaded", "empty"} {
		out, err := fns.GenerateUploadUrl(s70Parent, &cloudfunctions.GenerateUploadUrlRequest{}).Context(ctx).Do()
		if err != nil {
			return nil, err
		}

		r[key] = out.UploadUrl

		if key == "empty" {
			continue
		}

		if err := putSourceZip(ctx, e.Inst, r[key]); err != nil {
			return nil, err
		}
	}

	return r, deployUpload(ctx, fns, s70Deployed, r["deployed"])
}

// uploadURLWant is what uploadURLCreate deployed, as uploadURLRead reports it.
func uploadURLWant() servetest.Observed {
	return servetest.Observed{
		"function.entryPoint": `"hello"`,
		"function.labels.env": `"prod"`,
		"function.name":       `"` + s70Deployed + `"`,
		"function.runtime":    `"python312"`,
	}
}

func uploadURLRead(ctx context.Context, e *servetest.Env, _ servetest.Ref) (servetest.Observed, error) {
	fns, err := functionsClient(ctx, e)
	if err != nil {
		return nil, err
	}

	f, err := fns.Get(s70Deployed).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}

	return obs, observe(obs, "function", f)
}

// uploadURLCheck runs after the round trip: the URL that waited for its zip
// takes it, and both half done deploys finish. A URL works once.
func uploadURLCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	fns, err := functionsClient(ctx, e)
	if err != nil {
		return err
	}

	if err := putSourceZip(ctx, e.Inst, r["empty"]); err != nil {
		return err
	}

	for name, u := range map[string]string{s70Empty: r["empty"], s70Uploaded: r["uploaded"]} {
		if err := deployUpload(ctx, fns, name, u); err != nil {
			return fmt.Errorf("create %s after the round trip: %w", path.Base(name), err)
		}
	}

	err = deployUpload(ctx, fns, s70Parent+"/functions/rt-upload-again", r["empty"])

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != http.StatusBadRequest {
		return fmt.Errorf("%w: second create from one upload URL: %v, want 400", errMismatch, err)
	}

	return nil
}

func deployUpload(ctx context.Context, fns *cloudfunctions.ProjectsLocationsFunctionsService, name, uploadURL string) error {
	op, err := fns.Create(s70Parent, &cloudfunctions.CloudFunction{
		Name: name, EntryPoint: "hello", Runtime: "python312", HttpsTrigger: &cloudfunctions.HttpsTrigger{},
		SourceUploadUrl: uploadURL, Labels: map[string]string{"env": "prod"},
	}).Context(ctx).Do()
	if err != nil {
		return err
	}

	if !op.Done || op.Error != nil {
		return fmt.Errorf("%w: create %s: done %v, error %+v", errStatus, path.Base(name), op.Done, op.Error)
	}

	return nil
}

// putSourceZip uploads the source zip to an upload URL, on the instance that
// runs now: a round trip can move the server to another port.
func putSourceZip(ctx context.Context, inst *servetest.Instance, uploadURL string) error {
	u, err := url.Parse(uploadURL)
	if err != nil {
		return err
	}

	resp, err := rawCall(ctx, inst, http.MethodPut, inst.URL[servetest.GCP]+u.RequestURI(), s70Zip,
		map[string]string{"Content-Type": "application/zip"})
	if err != nil {
		return err
	}

	return resp.want("PUT source zip", http.StatusOK)
}

const (
	s69Bucket = "rt-resumable-bucket"
	s69Object = "big/object.txt"
	// s69Chunk is the smallest part a resumable upload takes before its last.
	s69Chunk = 256 * 1024
)

// s69Rest is the last part of the upload, sent after the round trip.
const s69Rest = "the rest, sent after the round trip"

// resumableCreate starts a resumable upload and sends its first part.
func resumableCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	c, err := gcsClient(ctx, e.Inst)
	if err != nil {
		return nil, err
	}

	defer c.Close()

	if err := c.Bucket(s69Bucket).Create(ctx, gcpProject, nil); err != nil {
		return nil, err
	}

	start, err := rawCall(ctx, e.Inst, http.MethodPost,
		e.Inst.URL[servetest.GCP]+"/upload/storage/v1/b/"+s69Bucket+"/o?uploadType=resumable",
		`{"name":"`+s69Object+`","contentType":"text/plain","metadata":{"owner":"rt"}}`,
		map[string]string{"Content-Type": "application/json"})
	if err != nil {
		return nil, err
	}

	if err := start.want("start session", http.StatusOK); err != nil {
		return nil, err
	}

	r := servetest.Ref{"session": start.Header.Get("Location")}

	part, err := resumablePut(ctx, e.Inst, r["session"], fmt.Sprintf("bytes 0-%d/*", s69Chunk-1), strings.Repeat("a", s69Chunk))
	if err != nil {
		return nil, err
	}

	return r, part.want("PUT first part", http.StatusPermanentRedirect)
}

// resumableWant is what resumableCreate sent, as resumableRead reports it.
func resumableWant() servetest.Observed {
	return servetest.Observed{"session.range": fmt.Sprintf("bytes=0-%d", s69Chunk-1)}
}

// resumableRead asks the session what it holds, as a client does to resume.
func resumableRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	resp, err := resumablePut(ctx, e.Inst, r["session"], "bytes */*", "")
	if err != nil {
		return nil, err
	}

	if resp.Status == http.StatusNotFound {
		return nil, fmt.Errorf("%w: session status 404: %s", servetest.ErrNotFound, resp.Body)
	}

	if err := resp.want("session status", http.StatusPermanentRedirect); err != nil {
		return nil, err
	}

	return servetest.Observed{"session.range": resp.Header.Get("Range")}, nil
}

// resumableCheck sends the last part after the round trip and reads the object.
func resumableCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	size := s69Chunk + len(s69Rest)

	resp, err := resumablePut(ctx, e.Inst, r["session"], fmt.Sprintf("bytes %d-%d/%d", s69Chunk, size-1, size), s69Rest)
	if err != nil {
		return err
	}

	if err := resp.want("PUT the rest", http.StatusOK); err != nil {
		return err
	}

	c, err := gcsClient(ctx, e.Inst)
	if err != nil {
		return err
	}

	defer c.Close()

	rd, err := c.Bucket(s69Bucket).Object(s69Object).NewReader(ctx)
	if err != nil {
		return err
	}

	defer rd.Close()

	b, err := io.ReadAll(rd)
	if err != nil {
		return err
	}

	if string(b) != strings.Repeat("a", s69Chunk)+s69Rest {
		return fmt.Errorf("%w: object has %d bytes, want the %d sent", errMismatch, len(b), size)
	}

	if ct := rd.Attrs.ContentType; ct != "text/plain" {
		return fmt.Errorf("%w: object has type %q, want the one the session started with", errMismatch, ct)
	}

	return nil
}

// resumablePut sends one part to a session URI, on the instance that runs now:
// a round trip can move the server to another port.
func resumablePut(ctx context.Context, inst *servetest.Instance, session, contentRange, body string) (*rawResponse, error) {
	u, err := url.Parse(session)
	if err != nil {
		return nil, err
	}

	return rawCall(ctx, inst, http.MethodPut, inst.URL[servetest.GCP]+u.RequestURI(), body,
		map[string]string{"Content-Range": contentRange})
}

const timeSeriesRowBucket = "rt-metrics-gcs"

// timeSeriesCreate reads an object twice, which sends request metrics, and
// writes a point of a custom metric.
func timeSeriesCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c, err := gcsClient(ctx, e.Inst)
	if err != nil {
		return nil, err
	}

	defer c.Close()

	b := c.Bucket(timeSeriesRowBucket)
	if err := b.Create(ctx, defaultProject, nil); err != nil {
		return nil, err
	}

	w := b.Object("k").NewWriter(ctx)
	if _, err := io.WriteString(w, "metric body"); err != nil {
		return nil, err
	}

	if err := w.Close(); err != nil {
		return nil, err
	}

	for range 2 {
		if err := timeSeriesGet(ctx, b); err != nil {
			return nil, err
		}
	}

	mon, err := monitoring.NewService(ctx, sdkconfig.GCP(e.Inst.URL[servetest.GCP]+"/", nil, "")...)
	if err != nil {
		return nil, err
	}

	at := time.Now().UTC().Truncate(time.Second)

	return servetest.Ref{"at": at.Format(time.RFC3339)}, gcpWritePoint(mon, "custom.googleapis.com/rt/depth", 7, at)
}

func timeSeriesGet(ctx context.Context, b *storage.BucketHandle) error {
	r, err := b.Object("k").NewReader(ctx)
	if err != nil {
		return err
	}

	return drain(r)
}

func timeSeriesWant() servetest.Observed {
	return servetest.Observed{"sent": "22 By", "custom": "7 at the written time"}
}

func timeSeriesRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	mon, err := monitoring.NewService(ctx, sdkconfig.GCP(e.Inst.URL[servetest.GCP]+"/", nil, "")...)
	if err != nil {
		return nil, err
	}

	list := func(filter string) (*monitoring.TimeSeries, error) {
		now := time.Now().UTC()

		res, err := mon.Projects.TimeSeries.List("projects/" + defaultProject).Filter(filter).
			IntervalStartTime(now.Add(-24 * time.Hour).Format(time.RFC3339)).
			IntervalEndTime(now.Add(time.Minute).Format(time.RFC3339)).Do()
		if err != nil {
			return nil, err
		}

		if len(res.TimeSeries) != 1 {
			return nil, fmt.Errorf("%d time series for %s: %w", len(res.TimeSeries), filter, servetest.ErrNotFound)
		}

		return res.TimeSeries[0], nil
	}

	sent, err := list(`metric.type="storage.googleapis.com/network/sent_bytes_count" AND resource.labels.bucket_name="` +
		timeSeriesRowBucket + `"`)
	if err != nil {
		return nil, err
	}

	total := 0.0
	for _, p := range sent.Points {
		total += *p.Value.DoubleValue
	}

	custom, err := list(`metric.type="custom.googleapis.com/rt/depth"`)
	if err != nil {
		return nil, err
	}

	when := "another time"
	if len(custom.Points) == 1 && custom.Points[0].Interval.EndTime == r["at"] {
		when = "the written time"
	}

	return servetest.Observed{
		"sent": fmt.Sprintf("%v %s", total, sent.Unit), "custom": fmt.Sprintf("%v at %s", *custom.Points[0].Value.DoubleValue, when),
	}, nil
}

// timeSeriesCheck reads the object once more, so the restored series goes on,
// and writes the custom series too soon after its restored point.
func timeSeriesCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	c, err := gcsClient(ctx, e.Inst)
	if err != nil {
		return err
	}

	defer c.Close()

	if err := timeSeriesGet(ctx, c.Bucket(timeSeriesRowBucket)); err != nil {
		return err
	}

	got, err := timeSeriesRead(ctx, e, r)
	if err != nil {
		return err
	}

	if got["sent"] != "33 By" {
		return fmt.Errorf("%w: sent bytes are %q after one more read, want 33 By", errMismatch, got["sent"])
	}

	mon, err := monitoring.NewService(ctx, sdkconfig.GCP(e.Inst.URL[servetest.GCP]+"/", nil, "")...)
	if err != nil {
		return err
	}

	at, err := time.Parse(time.RFC3339, r["at"])
	if err != nil {
		return err
	}

	if err := gcpWritePoint(mon, "custom.googleapis.com/rt/depth", 8, at.Add(time.Second)); err == nil {
		return fmt.Errorf("%w: a point one second after the restored one was accepted", errMismatch)
	}

	return nil
}

const s81Bucket = "rt-token-bucket"

// gcpAccessToken creates service account id in the default project with the
// admin token and returns an access token that iamcredentials generated for it.
func gcpAccessToken(ctx context.Context, inst *servetest.Instance, id string) (string, error) {
	admin := sdkconfig.GCP(inst.URL[servetest.GCP]+"/", inst.HTTPClient(), inst.AdminToken)

	accounts, err := gcpiam.NewService(ctx, admin...)
	if err != nil {
		return "", err
	}

	sa, err := accounts.Projects.ServiceAccounts.Create("projects/"+gcpProject, &gcpiam.CreateServiceAccountRequest{AccountId: id}).
		Context(ctx).Do()
	if err != nil {
		return "", err
	}

	creds, err := iamcredentials.NewService(ctx, admin...)
	if err != nil {
		return "", err
	}

	out, err := creds.Projects.ServiceAccounts.GenerateAccessToken("projects/-/serviceAccounts/"+sa.Email,
		&iamcredentials.GenerateAccessTokenRequest{Scope: []string{"https://www.googleapis.com/auth/cloud-platform"}}).Context(ctx).Do()
	if err != nil {
		return "", err
	}

	return out.AccessToken, nil
}

// tokenStorage is a Cloud Storage client that sends token.
func tokenStorage(ctx context.Context, e *servetest.Env, token string) (*storagev1.Service, error) {
	return storagev1.NewService(ctx, sdkconfig.GCP(e.Inst.URL[servetest.GCP]+"/storage/v1/", e.Inst.HTTPClient(), token)...)
}

// accessTokenCreate gets an access token for a new service account and creates
// a bucket with it.
func accessTokenCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	token, err := gcpAccessToken(ctx, e.Inst, "rt-token")
	if err != nil {
		return nil, err
	}

	svc, err := tokenStorage(ctx, e, token)
	if err != nil {
		return nil, err
	}

	if _, err := svc.Buckets.Insert(gcpProject, &storagev1.Bucket{Name: s81Bucket}).Context(ctx).Do(); err != nil {
		return nil, err
	}

	return servetest.Ref{"token": token}, nil
}

// accessTokenRead lists the project's buckets with the token.
func accessTokenRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := tokenStorage(ctx, e, r["token"])
	if err != nil {
		return nil, err
	}

	list, err := svc.Buckets.List(gcpProject).Prefix(s81Bucket).Context(ctx).Do()
	if httpStatusOf(err) == http.StatusUnauthorized {
		return nil, fmt.Errorf("%w: %w", servetest.ErrNotFound, err)
	}

	if err != nil {
		return nil, err
	}

	if len(list.Items) != 1 {
		return nil, fmt.Errorf("%w: %d buckets listed, want 1", errMismatch, len(list.Items))
	}

	return servetest.Observed{"bucket": list.Items[0].Name}, nil
}

// accessTokenCheck deletes the account of the token, which ends the token, and
// sends a token nobody issued.
func accessTokenCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	accounts, err := gcpiam.NewService(ctx, sdkconfig.GCP(e.Inst.URL[servetest.GCP]+"/", e.Inst.HTTPClient(), r["token"])...)
	if err != nil {
		return err
	}

	name := "projects/" + gcpProject + "/serviceAccounts/rt-token@" + gcpProject + ".iam.gserviceaccount.com"
	if _, err := accounts.Projects.ServiceAccounts.Delete(name).Context(ctx).Do(); err != nil {
		return err
	}

	for what, token := range map[string]string{"the token of a deleted account": r["token"], "an unknown token": "ya29.c.unknown"} {
		if _, err := accessTokenRead(ctx, e, servetest.Ref{"token": token}); !errors.Is(err, servetest.ErrNotFound) {
			return fmt.Errorf("%w: list with %s: %v, want a 401", errMismatch, what, err)
		}
	}

	return nil
}
