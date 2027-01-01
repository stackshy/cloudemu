package cloudfunctions

import (
	"context"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	sdrv "github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// The v2 API returns 1st gen functions too, with environment GEN_1. gcloud
// reads that field to choose the API for a function, so a 1st gen function it
// cannot read through v2 does not exist for it.

const (
	projectsSeg     = "projects"
	environmentGen1 = "GEN_1"
	retryPolicyOn   = "RETRY_POLICY_RETRY"
	retryPolicyOff  = "RETRY_POLICY_DO_NOT_RETRY"
	// eventFilterResource is the filter that carries a 1st gen event resource
	// other than a topic, which the v2 EventTrigger has no field for.
	eventFilterResource = "resource"
	// cloudSourceHost serves the Cloud Source Repositories URLs of a v1
	// sourceRepository.
	cloudSourceHost = "https://source.developers.google.com/"
)

// functionForV2 returns the function p names in its v2 shape, whichever
// generation it is.
func (h *Handler) functionForV2(ctx context.Context, p v2Path) (*gen2Function, error) {
	fn, err := h.gcp.GetGen2Function(ctx, p.fullName())
	if err == nil {
		return gen2FunctionOf(fn), nil
	}

	if !cerrors.IsNotFound(err) {
		return nil, err
	}

	// The answer for a function neither generation has in this location.
	notFound := err

	info, err := h.fn.GetFunction(ctx, p.fullName())
	if err != nil {
		return nil, err
	}

	found, err := h.gen1Functions(ctx, functionPath{project: p.project, location: p.location}, []sdrv.FunctionInfo{*info})
	if err != nil {
		return nil, err
	}

	if len(found) == 0 {
		return nil, notFound
	}

	out := gen1InV2(&found[0])

	return &out, nil
}

// gen1ListForV2 returns the 1st gen functions a v2 list of p covers.
func (h *Handler) gen1ListForV2(ctx context.Context, p v2Path) ([]gen2Function, error) {
	infos, err := h.fn.ListFunctions(ctx)
	if err != nil {
		return nil, err
	}

	gen1, err := h.gen1Functions(ctx, functionPath{project: p.project, location: p.location}, infos)
	if err != nil {
		return nil, err
	}

	out := make([]gen2Function, 0, len(gen1))
	for i := range gen1 {
		out = append(out, gen1InV2(&gen1[i]))
	}

	return out, nil
}

// gen1InV2 converts a 1st gen function to the v2 Function resource. Its
// serviceConfig.revision is the v1 versionId, the number the revision parameter
// of the v2 get takes. createTime stays unset: it only applies to 2nd gen.
func gen1InV2(cf *cloudFunction) gen2Function {
	out := gen2Function{
		Name:        cf.Name,
		Environment: environmentGen1,
		Description: cf.Description,
		State:       cf.Status,
		UpdateTime:  cf.UpdateTime,
		Labels:      cf.Labels,
		BuildConfig: &gen2BuildConfig{
			Build:          strings.Replace(cf.Name, "/functions/"+lastSegment(cf.Name), "/builds/"+cf.BuildID, 1),
			Runtime:        cf.Runtime,
			EntryPoint:     cf.EntryPoint,
			Source:         gen1SourceInV2(cf),
			DockerRegistry: cf.DockerRegistry,
		},
		ServiceConfig: &gen2ServiceConfig{
			ServiceAccountEmail:        cf.ServiceAccountEmail,
			TimeoutSeconds:             int32Field(timeoutSeconds(cf.Timeout)),
			IngressSettings:            cf.IngressSettings,
			EnvironmentVariables:       cf.EnvVariables,
			Revision:                   cf.VersionID,
			MaxInstanceCount:           cf.MaxInstances,
			MinInstanceCount:           cf.MinInstances,
			AllTrafficOnLatestRevision: boolPtr(true),
			VPCConnector:               cf.VPCConnector,
			VPCConnectorEgressSettings: cf.VPCConnectorEgressSettings,
		},
		EventTrigger: gen1TriggerInV2(cf.EventTrigger),
	}

	if cf.AvailableMemory > 0 {
		out.ServiceConfig.AvailableMemory = strconv.Itoa(int(cf.AvailableMemory)) + "M"
	}

	if cf.HTTPSTrigger != nil {
		out.URL = cf.HTTPSTrigger.URL
		out.ServiceConfig.URI = cf.HTTPSTrigger.URL
	}

	return out
}

func gen1TriggerInV2(et *eventTrigger) *gen2EventTrigger {
	if et == nil {
		return nil
	}

	out := &gen2EventTrigger{EventType: et.EventType, Service: et.Service, RetryPolicy: retryPolicyOff}

	if et.FailurePolicy != nil && et.FailurePolicy.Retry != nil {
		out.RetryPolicy = retryPolicyOn
	}

	// A Firestore document path can hold "/topics/" too, so the type decides.
	switch et.EventType {
	case "google.pubsub.topic.publish", "providers/cloud.pubsub/eventTypes/topic.publish",
		"google.cloud.pubsub.topic.v1.messagePublished":
		out.PubsubTopic = et.Resource
	default:
		out.EventFilters = []gen2EventFilter{{Attribute: eventFilterResource, Value: et.Resource}}
	}

	return out
}

// gen1SourceInV2 maps the v1 source fields onto the v2 source union.
func gen1SourceInV2(cf *cloudFunction) *gen2Source {
	switch {
	case cf.SourceUploadURL != "":
		return &gen2Source{StorageSource: &gen2StorageSource{SourceUploadURL: cf.SourceUploadURL}}
	case cf.SourceArchiveURL != "":
		bucket, object, _ := parseGCSURL(cf.SourceArchiveURL)

		return &gen2Source{StorageSource: &gen2StorageSource{Bucket: bucket, Object: object}}
	case cf.SourceRepository == nil:
		return nil
	}

	path, ok := strings.CutPrefix(cf.SourceRepository.URL, cloudSourceHost)
	if !ok {
		return &gen2Source{GitURI: cf.SourceRepository.URL}
	}

	return &gen2Source{RepoSource: repoSourceOf(path)}
}

// repoSourceOf reads the path of a Cloud Source Repositories URL:
//
//	projects/{p}/repos/{r}[/{moveable-aliases|fixed-aliases|revisions}/{v}][/paths/{dir}]
func repoSourceOf(path string) *gen2RepoSource {
	out := &gen2RepoSource{}
	path, out.Dir, _ = strings.Cut(path, "/paths/")

	for path != "" {
		var kind, value string

		kind, path, _ = strings.Cut(path, "/")
		value, path, _ = strings.Cut(path, "/")

		switch kind {
		case projectsSeg:
			out.ProjectID = value
		case "repos":
			out.RepoName = value
		case "moveable-aliases":
			out.BranchName = value
		case "fixed-aliases":
			out.TagName = value
		case "revisions":
			out.CommitSHA = value
		}
	}

	return out
}
