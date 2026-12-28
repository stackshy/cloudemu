package compute

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// InstanceTemplate is the in-memory record of a GCE instance template, global or regional
// (compute#instanceTemplate). Templates are immutable in GCP, so the request
// body is kept as-is in Spec and echoed on read; only the fields the emulator
// computes (id, creation time) are modeled. Host-dependent links are built by
// the wire handler.
type InstanceTemplate struct {
	Project   string          `json:"project,omitempty"`
	Name      string          `json:"name"`
	Region    string          `json:"region,omitempty"`
	Spec      json.RawMessage `json:"spec,omitempty"`
	CreatedAt string          `json:"createdAt,omitempty"`
}

// TemplateRef is how a managed instance group refers to a template: the bare
// name for a global one, "regions/{region}/{name}" for a regional one.
func TemplateRef(region, name string) string {
	if region == "" {
		return name
	}

	return "regions/" + region + "/" + name
}

func templateScopeLabel(region, name string) string {
	if region == "" {
		return "global/instanceTemplates/" + name
	}

	return "regions/" + region + "/instanceTemplates/" + name
}

// CreateInstanceTemplateGCP stores a template, rejecting a duplicate name.
//
//cloudemu:operation compute
//nolint:gocritic // hugeParam: value struct is the natural record shape here.
func (m *Mock) CreateInstanceTemplateGCP(_ context.Context, t InstanceTemplate) error {
	if t.Name == "" {
		return cerrors.New(cerrors.InvalidArgument, "instance template name is required")
	}

	if t.CreatedAt == "" {
		t.CreatedAt = m.opts.Clock.Now().UTC().Format(timeFormat)
	}

	t.Spec = append(json.RawMessage(nil), t.Spec...)
	t.Project = m.orDefault(t.Project)

	if !m.instTemplates.SetIfAbsent(scope.Key(t.Project, TemplateRef(t.Region, t.Name)), t) {
		return cerrors.Newf(cerrors.AlreadyExists, "The resource '%s' already exists", templateScopeLabel(t.Region, t.Name))
	}

	return nil
}

// GetInstanceTemplateGCP returns a template of project by name; an empty region
// is the global scope. An empty project is the default project.
func (m *Mock) GetInstanceTemplateGCP(project, region, name string) (InstanceTemplate, bool) {
	t, ok := m.instTemplates.Get(scope.Key(m.orDefault(project), TemplateRef(region, name)))
	if ok {
		t.Spec = append(json.RawMessage(nil), t.Spec...)
	}

	return t, ok
}

// ListInstanceTemplatesGCP returns the templates of project in one scope (an
// empty region is global), sorted by name.
func (m *Mock) ListInstanceTemplatesGCP(project, region string) []InstanceTemplate {
	all := m.instTemplates.All()
	out := make([]InstanceTemplate, 0, len(all))
	project = m.orDefault(project)

	for _, t := range all {
		if t.Project != project || t.Region != region {
			continue
		}

		t.Spec = append(json.RawMessage(nil), t.Spec...)
		out = append(out, t)
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out
}

// AllInstanceTemplatesGCP returns every template of project across scopes,
// global first, then by region and name.
func (m *Mock) AllInstanceTemplatesGCP(project string) []InstanceTemplate {
	project = m.orDefault(project)

	var out []InstanceTemplate

	for _, t := range m.instTemplates.All() {
		if t.Project == project {
			t.Spec = append(json.RawMessage(nil), t.Spec...)
			out = append(out, t)
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Region != out[j].Region {
			return out[i].Region < out[j].Region
		}

		return out[i].Name < out[j].Name
	})

	return out
}

// DeleteInstanceTemplateGCP removes a template. A template a managed instance
// group still uses cannot be deleted, as in GCP.
//
//cloudemu:operation compute
func (m *Mock) DeleteInstanceTemplateGCP(_ context.Context, project, region, name string) error {
	m.templateUse.Lock()
	defer m.templateUse.Unlock()

	project = m.orDefault(project)
	ref := TemplateRef(region, name)
	key := scope.Key(project, ref)

	if _, ok := m.instTemplates.Get(key); !ok {
		return cerrors.Newf(cerrors.NotFound, "The resource '%s' was not found", templateScopeLabel(region, name))
	}

	migs := m.migs.All()
	for k := range migs {
		igm := migs[k]
		if igm.Project == project && migUsesTemplate(&igm, project, region, name) {
			return cerrors.NewReasonf(cerrors.FailedPrecondition, netdriver.GCPReasonResourceInUse,
				"The instance_template resource 'projects/%s/%s' is already being used by '%s'",
				project, templateScopeLabel(region, name), migUsageLabel(project, &igm))
		}
	}

	m.instTemplates.Delete(key)

	return nil
}

func migUsageLabel(project string, igm *InstanceGroupManager) string {
	scope := "zones/" + igm.Zone
	if igm.Zone == "" {
		scope = "regions/" + igm.Region
	}

	return "projects/" + project + "/" + scope + "/instanceGroupManagers/" + igm.Name
}

// migUsesTemplate reports whether the group references the template: through
// its top-level template or any versions[] entry (a canary included). Refs
// are bare names, partial paths or full URLs; the wire layer has already
// resolved numeric ids to names, so a ref matches on project, region and name.
func migUsesTemplate(igm *InstanceGroupManager, project, region, name string) bool {
	for _, ref := range migTemplateRefs(igm) {
		refProject, refRegion, refName := parseTemplateRefParts(igm.Project, ref)
		if refProject == project && refRegion == region && refName == name {
			return true
		}
	}

	return false
}

// migTemplateRefs returns the non-empty template refs of a group: its
// top-level template and those of its spec and versions.
func migTemplateRefs(igm *InstanceGroupManager) []string {
	refs := []string{igm.InstanceTemplate}

	var spec struct {
		InstanceTemplate string `json:"instanceTemplate"`
		Versions         []struct {
			InstanceTemplate string `json:"instanceTemplate"`
		} `json:"versions"`
	}

	if json.Unmarshal(igm.Spec, &spec) == nil {
		refs = append(refs, spec.InstanceTemplate)

		for _, v := range spec.Versions {
			refs = append(refs, v.InstanceTemplate)
		}
	}

	return slices.DeleteFunc(refs, func(ref string) bool { return ref == "" })
}

// checkTemplatesExist fails with NotFound when the group names a template that
// does not exist. Caller holds m.templateUse.
func (m *Mock) checkTemplatesExist(igm *InstanceGroupManager) error {
	for _, ref := range migTemplateRefs(igm) {
		project, region, name := parseTemplateRefParts(igm.Project, ref)
		if !m.instTemplates.Has(scope.Key(project, TemplateRef(region, name))) {
			return cerrors.Newf(cerrors.NotFound, "The resource 'projects/%s/%s' was not found", project, templateScopeLabel(region, name))
		}
	}

	return nil
}

func parseTemplateRefParts(defaultProject, ref string) (project, region, name string) {
	parts := strings.Split(strings.Trim(ref, "/"), "/")
	project, name = defaultProject, parts[len(parts)-1]

	for i := 0; i+1 < len(parts); i++ {
		switch parts[i] {
		case "projects":
			project = parts[i+1]
		case "regions":
			region = parts[i+1]
		}
	}

	return project, region, name
}
