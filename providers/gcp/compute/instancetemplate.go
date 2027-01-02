package compute

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"sort"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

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
func (m *Mock) CreateInstanceTemplateGCP(ctx context.Context, t driver.GCPInstanceTemplate) error {
	if t.Name == "" || !hasProperties(t.Spec) {
		return cerrors.New(cerrors.InvalidArgument, "instance template name and properties are required")
	}

	if t.Region != "" {
		if _, err := m.GetRegionGCP(scope.WithProject(ctx, m.orDefault(t.Project)), t.Region); err != nil {
			return err
		}
	}

	if err := driver.ValidateGCPResourceName(t.Name); err != nil {
		return err
	}

	if t.CreatedAt == "" {
		t.CreatedAt = m.opts.Clock.Now().UTC().Format(timeFormat)
	}

	t.Spec = append(json.RawMessage(nil), t.Spec...)
	t.Project = m.orDefault(t.Project)

	if !m.instTemplates.SetIfAbsent(scope.Key(t.Project, driver.GCPTemplateRef(t.Region, t.Name)), t) {
		return cerrors.Newf(cerrors.AlreadyExists, "The resource '%s' already exists", templateScopeLabel(t.Region, t.Name))
	}

	return nil
}

// hasProperties reports whether a template body has properties. A caller of the
// Go API can leave the whole body out.
func hasProperties(spec json.RawMessage) bool {
	if len(spec) == 0 {
		return true
	}

	var body struct {
		Properties json.RawMessage `json:"properties"`
	}

	return json.Unmarshal(spec, &body) == nil && len(body.Properties) > 0
}

// GetInstanceTemplateGCP returns a template of project by its name or its
// numeric id, as the API takes either; an empty region is the global scope. An
// empty project is the default project.
func (m *Mock) GetInstanceTemplateGCP(_ context.Context, project, region, name string) (*driver.GCPInstanceTemplate, error) {
	if t, ok := m.instTemplates.Get(scope.Key(m.orDefault(project), driver.GCPTemplateRef(region, name))); ok {
		t.Spec = slices.Clone(t.Spec)
		return &t, nil
	}

	for _, t := range m.templatesOf(project, func(t *driver.GCPInstanceTemplate) bool { return t.Region == region }) {
		if driver.GCPInstanceTemplateID(region, t.Name) == name {
			return &t, nil
		}
	}

	return nil, notFoundAt("projects/" + m.orDefault(project) + "/" + templateScopeLabel(region, name))
}

// ListInstanceTemplatesGCP returns the templates of project in one scope (an
// empty region is global), sorted by name.
func (m *Mock) ListInstanceTemplatesGCP(_ context.Context, project, region string) ([]driver.GCPInstanceTemplate, error) {
	return m.templatesOf(project, func(t *driver.GCPInstanceTemplate) bool { return t.Region == region }), nil
}

// AllInstanceTemplatesGCP returns every template of project across scopes,
// global first, then by region and name.
func (m *Mock) AllInstanceTemplatesGCP(_ context.Context, project string) ([]driver.GCPInstanceTemplate, error) {
	return m.templatesOf(project, func(*driver.GCPInstanceTemplate) bool { return true }), nil
}

// templatesOf returns copies of the templates of project that keep accepts, by
// region and name.
func (m *Mock) templatesOf(project string, keep func(*driver.GCPInstanceTemplate) bool) []driver.GCPInstanceTemplate {
	all := m.instTemplates.All()
	out := make([]driver.GCPInstanceTemplate, 0, len(all))
	project = m.orDefault(project)

	for _, t := range all {
		if t.Project == project && keep(&t) {
			t.Spec = slices.Clone(t.Spec)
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
	ref := driver.GCPTemplateRef(region, name)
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

func migUsageLabel(project string, igm *driver.GCPInstanceGroupManager) string {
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
func migUsesTemplate(igm *driver.GCPInstanceGroupManager, project, region, name string) bool {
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
func migTemplateRefs(igm *driver.GCPInstanceGroupManager) []string {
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
func (m *Mock) checkTemplatesExist(igm *driver.GCPInstanceGroupManager) error {
	for _, ref := range migTemplateRefs(igm) {
		project, region, name := parseTemplateRefParts(igm.Project, ref)
		if !m.instTemplates.Has(scope.Key(project, driver.GCPTemplateRef(region, name))) {
			return cerrors.Newf(cerrors.NotFound, "The resource 'projects/%s/%s' was not found", project, templateScopeLabel(region, name))
		}
	}

	return nil
}

// dropMissingTemplates removes the references of igm to templates that no
// longer exist, and the versions that named them. The first remaining version
// takes the place of a removed top-level template. Caller holds m.templateUse.
func (m *Mock) dropMissingTemplates(igm *driver.GCPInstanceGroupManager) {
	gone := func(ref string) bool {
		return ref != "" && m.checkTemplatesExist(&driver.GCPInstanceGroupManager{Project: igm.Project, InstanceTemplate: ref}) != nil
	}

	if !slices.ContainsFunc(migTemplateRefs(igm), gone) {
		return
	}

	if gone(igm.InstanceTemplate) {
		igm.InstanceTemplate = ""
	}

	var spec map[string]json.RawMessage
	if json.Unmarshal(igm.Spec, &spec) != nil {
		return
	}

	templateOf := func(body map[string]json.RawMessage) (ref string) {
		_ = json.Unmarshal(body["instanceTemplate"], &ref)

		return ref
	}

	if gone(templateOf(spec)) {
		delete(spec, "instanceTemplate")
	}

	var versions []map[string]json.RawMessage
	if json.Unmarshal(spec["versions"], &versions) == nil {
		versions = slices.DeleteFunc(versions, func(v map[string]json.RawMessage) bool { return gone(templateOf(v)) })

		if len(versions) == 0 {
			delete(spec, "versions")
		} else {
			spec["versions"], _ = json.Marshal(versions)
			igm.InstanceTemplate = cmp.Or(igm.InstanceTemplate, templateOf(versions[0]))
		}
	}

	igm.Spec, _ = json.Marshal(spec)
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
