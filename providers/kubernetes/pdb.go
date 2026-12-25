package kubernetes

import (
	"net/http"
	"sort"

	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
)

// apiGroupPolicy is the API group PodDisruptionBudget lives under:
// /apis/policy/v1/...
const apiGroupPolicy = "policy"

// servePDBs dispatches /apis/policy/v1/.../poddisruptionbudgets.
//
// PDBs are here because real Helm charts create them as a matter of course:
// a chart that renders a Deployment and a Service almost always renders a PDB
// alongside. Without the resource, `helm install` fails at object-building
// with "no matches for kind PodDisruptionBudget", which stops the release
// before any of the workload resources the emulator DOES support are reached.
// Supporting the workload kinds but not the PDB that ships with them means a
// realistic chart still cannot be installed.
func (s *ClusterState) servePDBs(w http.ResponseWriter, r *http.Request, route *Route) {
	if route.APIGroup != apiGroupPolicy || route.APIVersion != apiVersionV1 {
		k8sstatus.WriteNotFound(w, "k8s api: poddisruptionbudgets are only served at /apis/policy/v1")

		return
	}

	if route.Namespace == "" {
		if r.Method != http.MethodGet {
			k8sstatus.WriteMethodNotAllowed(w, "k8s api: poddisruptionbudgets cluster-wide: method not allowed: "+r.Method)

			return
		}

		s.listPDBs(w, r, "")

		return
	}

	if !s.namespaceExists(route.Namespace) {
		k8sstatus.WriteNotFound(w, "k8s api: namespace not found: "+route.Namespace)

		return
	}

	if route.Name == "" {
		s.servePDBCollection(w, r, route)

		return
	}

	s.servePDBItem(w, r, route)
}

func (s *ClusterState) servePDBCollection(w http.ResponseWriter, r *http.Request, route *Route) {
	switch r.Method {
	case http.MethodGet:
		s.listPDBs(w, r, route.Namespace)
	case http.MethodPost:
		s.createPDB(w, r, route)
	default:
		k8sstatus.WriteMethodNotAllowed(w, "k8s api: poddisruptionbudgets collection: method not allowed: "+r.Method)
	}
}

func (s *ClusterState) servePDBItem(w http.ResponseWriter, r *http.Request, route *Route) {
	switch r.Method {
	case http.MethodGet:
		s.getPDB(w, r, route)
	case http.MethodPut:
		s.replacePDB(w, r, route)
	case http.MethodDelete:
		s.deletePDB(w, r, route)
	default:
		k8sstatus.WriteMethodNotAllowed(w, "k8s api: poddisruptionbudget: method not allowed: "+r.Method)
	}
}

func pdbKey(namespace, name string) string { return namespace + "/" + name }

func (s *ClusterState) createPDB(w http.ResponseWriter, r *http.Request, route *Route) {
	var in policyv1.PodDisruptionBudget
	if !readJSON(w, r, &in) {
		return
	}

	if in.Name == "" {
		k8sstatus.WriteBadRequest(w, "k8s api: poddisruptionbudget name is required")

		return
	}

	if rejectURLMismatch(w, "", in.Namespace, "", route.Namespace) {
		return
	}

	in.Namespace = route.Namespace

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.pdbs[pdbKey(in.Namespace, in.Name)]; exists {
		k8sstatus.WriteAlreadyExists(w, "k8s api: poddisruptionbudget already exists: "+pdbKey(in.Namespace, in.Name))

		return
	}

	s.stamp(&in.ObjectMeta, r)
	in.TypeMeta = metav1.TypeMeta{Kind: "PodDisruptionBudget", APIVersion: "policy/v1"}

	// Real PDB status is computed by the disruption controller from live pods.
	// There is no controller here, so report the shape a client expects without
	// inventing eviction semantics the emulator cannot honor.
	in.Status = policyv1.PodDisruptionBudgetStatus{ObservedGeneration: 1}

	if isDryRun(r) {
		k8sstatus.WriteJSON(w, http.StatusCreated, &in)

		return
	}

	s.pdbs[pdbKey(in.Namespace, in.Name)] = &in
	s.observePDB(EventAdded, &in)

	k8sstatus.WriteJSON(w, http.StatusCreated, &in)
}

func (s *ClusterState) getPDB(w http.ResponseWriter, r *http.Request, route *Route) {
	s.mu.Lock()
	defer s.mu.Unlock()

	pdb, ok := s.pdbs[pdbKey(route.Namespace, route.Name)]
	if !ok {
		k8sstatus.WriteNotFound(w, "k8s api: poddisruptionbudget not found: "+route.Name)

		return
	}

	s.refreshPDBStatusLocked(pdb)
	s.writeObject(w, r, pdb)
}

func (s *ClusterState) replacePDB(w http.ResponseWriter, r *http.Request, route *Route) {
	var in policyv1.PodDisruptionBudget
	if !readJSON(w, r, &in) {
		return
	}

	if rejectUpdateMismatch(w, in.Name, in.Namespace, route.Name, route.Namespace) {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	key := pdbKey(route.Namespace, route.Name)

	existing, ok := s.pdbs[key]
	if !ok {
		k8sstatus.WriteNotFound(w, "k8s api: poddisruptionbudget not found: "+route.Name)

		return
	}

	in.Namespace, in.Name = route.Namespace, route.Name
	in.CreationTimestamp = existing.CreationTimestamp
	in.UID = existing.UID
	in.ResourceVersion = s.rvForRequestLocked(r)
	in.TypeMeta = metav1.TypeMeta{Kind: "PodDisruptionBudget", APIVersion: "policy/v1"}
	in.Status = existing.Status
	in.DeletionTimestamp, in.DeletionGracePeriodSeconds = existing.DeletionTimestamp, existing.DeletionGracePeriodSeconds

	if rejectNewFinalizers(w, apiGroupPolicy, "PodDisruptionBudget", existing, &in) {
		return
	}

	if isDryRun(r) {
		k8sstatus.WriteJSON(w, http.StatusOK, &in)

		return
	}

	if finalizersDrained(&in.ObjectMeta) {
		delete(s.pdbs, key)
		s.observePDB(EventDeleted, &in)
	} else {
		s.pdbs[key] = &in
		s.observePDB(EventModified, &in)
	}

	k8sstatus.WriteJSON(w, http.StatusOK, &in)
}

func (s *ClusterState) deletePDB(w http.ResponseWriter, r *http.Request, route *Route) {
	s.mu.Lock()
	defer s.mu.Unlock()

	key := pdbKey(route.Namespace, route.Name)

	pdb, ok := s.pdbs[key]
	if !ok {
		k8sstatus.WriteNotFound(w, "k8s api: poddisruptionbudget not found: "+route.Name)

		return
	}

	if !checkPreconditions(w, r, "PodDisruptionBudget", pdb) {
		return
	}

	if isDryRun(r) {
		writePDBDeleted(w)

		return
	}

	s.applyPropagationLocked(r, apiGroupPolicy, "PodDisruptionBudget", pdb)

	if !s.markForDeletion(&pdb.ObjectMeta) {
		delete(s.pdbs, key)
		s.observePDB(EventDeleted, pdb)
	} else {
		pdb.ResourceVersion = s.nextClusterRVLocked()
	}

	writePDBDeleted(w)
}

// observePDB tells the garbage collector of a change: PDBs have no watch.
func (s *ClusterState) observePDB(event string, pdb *policyv1.PodDisruptionBudget) {
	s.gc.observe(event, objRef{
		kind: schema.GroupKind{Group: apiGroupPolicy, Kind: kindPDB}, namespace: pdb.Namespace, name: pdb.Name,
	}, pdb)
}

func writePDBDeleted(w http.ResponseWriter) {
	k8sstatus.WriteJSON(w, http.StatusOK, &metav1.Status{
		TypeMeta: metav1.TypeMeta{Kind: kindStatus, APIVersion: apiVersionV1}, Status: metav1.StatusSuccess,
	})
}

// listPDBs lists one namespace, or every namespace when namespace is "".
func (s *ClusterState) listPDBs(w http.ResponseWriter, r *http.Request, namespace string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	items := make([]policyv1.PodDisruptionBudget, 0, len(s.pdbs))

	for _, pdb := range s.pdbs {
		if namespace == "" || pdb.Namespace == namespace {
			s.refreshPDBStatusLocked(pdb)
			items = append(items, *pdb)
		}
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].Namespace != items[j].Namespace {
			return items[i].Namespace < items[j].Namespace
		}

		return items[i].Name < items[j].Name
	})

	items, cont, ok := listPage(s, items, w, r)
	if !ok {
		return
	}

	s.writeList(w, r, &policyv1.PodDisruptionBudgetList{
		TypeMeta: metav1.TypeMeta{APIVersion: "policy/v1", Kind: "PodDisruptionBudgetList"},
		ListMeta: metav1.ListMeta{Continue: cont},
		Items:    items,
	})
}
