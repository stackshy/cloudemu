package kubernetes

import (
	"io"
	"net/http"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
)

// projectRequestPath is the POST-only `oc new-project` verb. A ProjectRequest is
// not a stored kind — posting one provisions a namespace and its paired Project.
const projectRequestPath = "/apis/project.openshift.io/v1/projectrequests"

// serveProjectRequestList answers GET on the projectrequests collection the way
// a real cluster does — with a metav1.Status(Success), NOT a list. `oc
// new-project` issues this GET as a "may I request projects?" pre-flight and
// decodes the result client-side; its project.openshift.io/v1 scheme registers
// Project/ProjectList/ProjectRequest but NOT ProjectRequestList, so returning a
// list kind fails oc's decode and aborts the command. Status is universally
// registered, so oc decodes it and (Success) proceeds to POST the request. On
// this unauthenticated backend anyone may request a project.
func serveProjectRequestList(w http.ResponseWriter) {
	k8sstatus.WriteJSON(w, http.StatusOK, map[string]any{
		"apiVersion": "v1",
		"kind":       "Status",
		"metadata":   map[string]any{},
		"status":     "Success",
		"message":    "You may request a new project.",
	})
}

// serveProjectRequest implements `oc new-project`: it creates the backing
// Namespace (the real tenancy boundary) and the paired Project object, then
// returns the Project. On a real cluster the project controller creates the
// Namespace from the request; the emulator does both inline so the new project
// is immediately usable for `oc apply`.
func (s *ClusterState) serveProjectRequest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Metadata struct {
			Name string `json:"name"`
		} `json:"metadata"`
		DisplayName string `json:"displayName"`
		Description string `json:"description"`
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		k8sstatus.WriteBadRequest(w, "k8s api: read body: "+err.Error())

		return
	}

	if err := decodeObject(body, &req); err != nil {
		k8sstatus.WriteError(w, err)

		return
	}

	name := req.Metadata.Name
	if name == "" {
		k8sstatus.WriteBadRequest(w, "openshift: projectrequest metadata.name is required")

		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	st := s.reg.getStore(apiGroupOSProject, "v1", "projects")
	if st == nil {
		k8sstatus.WriteNotFound(w, "openshift: project store unavailable")

		return
	}

	if _, exists := st.items[objKey("", name)]; exists {
		k8sstatus.WriteAlreadyExists(w, "openshift: project already exists: "+name)

		return
	}

	s.ensureNamespaceLocked(name)

	proj := newProjectObject(name, req.DisplayName, req.Description)
	proj.SetCreationTimestamp(s.now())
	reconcileProject(s, proj)
	s.stampRegistryRVLocked(proj)
	st.items[objKey("", name)] = proj
	st.watch.publish(EventAdded, "", *proj.DeepCopy())

	k8sstatus.WriteJSON(w, http.StatusCreated, proj)
}

// ensureNamespaceLocked creates the namespace (and its default ServiceAccount)
// if absent, mirroring createNamespace's bootstrap. Callers hold s.mu.
func (s *ClusterState) ensureNamespaceLocked(name string) {
	if _, ok := s.namespaces[name]; ok {
		return
	}

	ns := s.newNamespaceObject(name)
	s.namespaces[name] = ns

	sa := s.newServiceAccountObject(name, "default")
	s.serviceAccounts[serviceAccountKey(name, "default")] = sa

	s.wNamespaces.publish(EventAdded, "", *ns.DeepCopy())
	s.wServiceAccounts.publish(EventAdded, name, *sa.DeepCopy())
}

// ensureProjectNamespaceLocked gives Project name its Namespace, and copies the
// project's openshift.io/* annotations (the sa.scc.* ranges pod admission reads,
// display name, description) onto the namespace where it has none of its own.
// Callers hold s.mu.
func (s *ClusterState) ensureProjectNamespaceLocked(name string, ann map[string]string) {
	s.ensureNamespaceLocked(name)

	ns := s.namespaces[name]
	changed := false

	for k, v := range ann {
		if !strings.HasPrefix(k, "openshift.io/") {
			continue
		}

		if _, ok := ns.Annotations[k]; ok {
			continue
		}

		if ns.Annotations == nil {
			ns.Annotations = map[string]string{}
		}

		ns.Annotations[k] = v
		changed = true
	}

	if changed {
		ns.ResourceVersion = s.nextClusterRVLocked()
		s.wNamespaces.publish(EventModified, "", *ns.DeepCopy())
	}
}

// newProjectObject builds a project.openshift.io/v1 Project. displayName and
// description, when set, become the openshift.io/{display-name,description}
// annotations a real ProjectRequest records.
func newProjectObject(name, displayName, description string) *unstructured.Unstructured {
	annotations := map[string]any{}
	if displayName != "" {
		annotations["openshift.io/display-name"] = displayName
	}

	if description != "" {
		annotations["openshift.io/description"] = description
	}

	proj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": apiGroupOSProject + "/v1",
		"kind":       "Project",
		"metadata": map[string]any{
			"name":        name,
			"annotations": annotations,
		},
		"status": map[string]any{"phase": "Active"},
	}}
	proj.SetUID(types.UID(newUID()))
	proj.SetGeneration(1)

	return proj
}

// syncProjectLocked gives namespace name its Project when this is an OpenShift
// cluster and the Project is missing. On OpenShift a Project is the view of a
// Namespace, so every namespace has one. Callers hold s.mu.
func (s *ClusterState) syncProjectLocked(name string) {
	if s.flavor != FlavorOpenShift {
		return
	}

	st := s.reg.getStore(apiGroupOSProject, "v1", "projects")
	if st == nil {
		return
	}

	if _, exists := st.items[objKey("", name)]; exists {
		return
	}

	proj := newProjectObject(name, "", "")
	proj.SetCreationTimestamp(s.now())
	reconcileProject(s, proj)
	s.stampRegistryRVLocked(proj)
	st.items[objKey("", name)] = proj
	st.watch.publish(EventAdded, "", *proj.DeepCopy())
}

// removeProjectLocked drops the Project of a deleted namespace. Callers hold
// s.mu. A project that is already gone (the delete started from the project)
// is a no-op.
func (s *ClusterState) removeProjectLocked(name string) {
	if s.flavor != FlavorOpenShift {
		return
	}

	st := s.reg.getStore(apiGroupOSProject, "v1", "projects")
	if st == nil {
		return
	}

	proj, ok := st.items[objKey("", name)]
	if !ok {
		return
	}

	delete(st.items, objKey("", name))
	s.stampRegistryRVLocked(proj)
	st.watch.publish(EventDeleted, "", *proj.DeepCopy())
}

// backfillProjectsLocked creates the missing Project of every namespace. It runs
// at bootstrap, for the system namespaces.
func (s *ClusterState) backfillProjectsLocked() {
	for name := range s.namespaces {
		s.syncProjectLocked(name)
	}
}

// deleteProjectNamespace is the Project onDelete hook: deleting a project
// deletes its namespace and everything in it, as on a real cluster. The project
// is already out of its store, so the namespace delete's own project cleanup
// finds nothing to do. Runs under s.mu.
func deleteProjectNamespace(s *ClusterState, obj *unstructured.Unstructured) {
	if ns, ok := s.namespaces[obj.GetName()]; ok {
		s.deleteNamespaceLocked(ns)
	}
}
