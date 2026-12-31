package kubernetes

import (
	"sort"
	"strconv"
	"strings"

	policyv1 "k8s.io/api/policy/v1"
	apivalidation "k8s.io/apimachinery/pkg/api/validation"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/apimachinery/pkg/util/validation/field"
)

// apiGroupPolicy is the API group PodDisruptionBudget lives under:
// /apis/policy/v1/...
const apiGroupPolicy = "policy"

// pdbSingular is the singular resource name of a PodDisruptionBudget.
const pdbSingular = "poddisruptionbudget"

const maxPercent = 100

// doPDBs serves /apis/policy/v1/.../poddisruptionbudgets.
//
// PDBs are here because real Helm charts create them as a matter of course:
// a chart that renders a Deployment and a Service almost always renders a PDB
// alongside. Without the resource, `helm install` fails at object-building
// with "no matches for kind PodDisruptionBudget", which stops the release
// before any of the workload resources the emulator DOES support are reached.
// Supporting the workload kinds but not the PDB that ships with them means a
// realistic chart still cannot be installed.
func (s *ClusterState) doPDBs(req *Request) (*Result, error) {
	return s.doNamespaced(req, &namespacedKind{
		group: apiGroupPolicy, plural: resourcePDBs, item: pdbSingular,
		list: s.listPDBs, create: s.createPDB, get: s.getPDB, update: s.replacePDB, del: s.deletePDB,
	})
}

func pdbKey(namespace, name string) string { return namespace + "/" + name }

func (s *ClusterState) createPDB(req *Request, namespace string) (*Result, error) {
	var in policyv1.PodDisruptionBudget
	if err := decodeObject(req.Body, &in); err != nil {
		return nil, err
	}

	if in.Name == "" {
		return nil, badRequest("poddisruptionbudget name is required")
	}

	if err := urlMismatch("", in.Namespace, "", namespace); err != nil {
		return nil, err
	}

	in.Namespace = namespace

	if err := pdbSpecError(&in); err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.pdbs[pdbKey(in.Namespace, in.Name)]; exists {
		return nil, objectAlreadyExists(apiGroupPolicy, resourcePDBs, in.Name)
	}

	s.stamp(&in.ObjectMeta, req)
	in.TypeMeta = metav1.TypeMeta{Kind: "PodDisruptionBudget", APIVersion: "policy/v1"}

	// Real PDB status is computed by the disruption controller from live pods.
	// There is no controller here, so report the shape a client expects without
	// inventing eviction semantics the emulator cannot honor.
	in.Status = policyv1.PodDisruptionBudgetStatus{ObservedGeneration: 1}

	if req.dryRun() {
		return &Result{Object: in.DeepCopy(), Created: true}, nil
	}

	s.pdbs[pdbKey(in.Namespace, in.Name)] = &in
	s.observePDB(EventAdded, &in)

	return &Result{Object: in.DeepCopy(), Created: true}, nil
}

func (s *ClusterState) getPDB(_ *Request, namespace, name string) (*Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	pdb, ok := s.pdbs[pdbKey(namespace, name)]
	if !ok {
		return nil, objectNotFound(apiGroupPolicy, resourcePDBs, name)
	}

	s.refreshPDBStatusLocked(pdb)

	return typedObject(pdb.DeepCopy()), nil
}

func (s *ClusterState) replacePDB(req *Request, namespace, name string) (*Result, error) {
	var in policyv1.PodDisruptionBudget
	if err := decodeObject(req.Body, &in); err != nil {
		return nil, err
	}

	if err := updateMismatch(in.Name, in.Namespace, name, namespace); err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	key := pdbKey(namespace, name)

	existing, ok := s.pdbs[key]
	if !ok {
		return nil, objectNotFound(apiGroupPolicy, resourcePDBs, name)
	}

	in.Namespace, in.Name = namespace, name
	in.CreationTimestamp = existing.CreationTimestamp
	in.UID = existing.UID
	in.ResourceVersion = s.rvForLocked(req)
	in.TypeMeta = metav1.TypeMeta{Kind: "PodDisruptionBudget", APIVersion: "policy/v1"}
	in.Status = existing.Status
	in.DeletionTimestamp, in.DeletionGracePeriodSeconds = existing.DeletionTimestamp, existing.DeletionGracePeriodSeconds

	if err := newFinalizersError(apiGroupPolicy, "PodDisruptionBudget", existing, &in); err != nil {
		return nil, err
	}

	if err := pdbSpecError(&in); err != nil {
		return nil, err
	}

	if req.dryRun() {
		return &Result{Object: in.DeepCopy()}, nil
	}

	if finalizersDrained(&in.ObjectMeta) {
		delete(s.pdbs, key)
		s.observePDB(EventDeleted, &in)
	} else {
		s.pdbs[key] = &in
		s.observePDB(EventModified, &in)
	}

	return &Result{Object: in.DeepCopy()}, nil
}

func (s *ClusterState) deletePDB(req *Request, namespace, name string) (*Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	key := pdbKey(namespace, name)

	pdb, ok := s.pdbs[key]
	if !ok {
		return nil, objectNotFound(apiGroupPolicy, resourcePDBs, name)
	}

	if err := preconditionsError(&req.Options.Delete, req.Group, "PodDisruptionBudget", pdb); err != nil {
		return nil, err
	}

	if req.dryRun() {
		return pdbDeleted(), nil
	}

	s.propagateLocked(&req.Options.Delete, apiGroupPolicy, "PodDisruptionBudget", pdb)

	if !s.markForDeletion(&pdb.ObjectMeta) {
		delete(s.pdbs, key)
		s.observePDB(EventDeleted, pdb)
	} else {
		pdb.ResourceVersion = s.nextClusterRVLocked()
	}

	return pdbDeleted(), nil
}

// observePDB tells the garbage collector of a change: PDBs have no watch.
func (s *ClusterState) observePDB(event string, pdb *policyv1.PodDisruptionBudget) {
	s.gc.observe(event, objRef{
		kind: schema.GroupKind{Group: apiGroupPolicy, Kind: kindPDB}, namespace: pdb.Namespace, name: pdb.Name,
	}, pdb)
}

// pdbSpecError refuses the minAvailable and maxUnavailable values that the
// apiserver refuses (ValidatePodDisruptionBudgetSpec).
func pdbSpecError(pdb *policyv1.PodDisruptionBudget) error {
	path := field.NewPath("spec")
	minAvailable, maxUnavailable := pdb.Spec.MinAvailable, pdb.Spec.MaxUnavailable

	var errs field.ErrorList

	if minAvailable != nil && maxUnavailable != nil {
		errs = append(errs, field.Invalid(path, pdb.Spec, "minAvailable and maxUnavailable cannot be both set"))
	}

	errs = append(errs, countOrPercentErrors(minAvailable, path.Child("minAvailable"))...)
	errs = append(errs, countOrPercentErrors(maxUnavailable, path.Child("maxUnavailable"))...)

	return invalidFields(kindPDB+"."+apiGroupPolicy, kindPDB, pdb.Name, errs)
}

// countOrPercentErrors checks for a number that is not negative, or a
// percentage up to 100%.
func countOrPercentErrors(value *intstr.IntOrString, path *field.Path) field.ErrorList {
	if value == nil {
		return nil
	}

	if value.Type == intstr.Int {
		return apivalidation.ValidateNonnegativeField(int64(value.IntVal), path)
	}

	var errs field.ErrorList

	for _, msg := range validation.IsValidPercent(value.StrVal) {
		errs = append(errs, field.Invalid(path, value, msg))
	}

	if len(errs) > 0 {
		return errs
	}

	// A number that is too long for an int is over 100 too.
	if percent, err := strconv.Atoi(strings.TrimSuffix(value.StrVal, "%")); err != nil || percent > maxPercent {
		errs = append(errs, field.Invalid(path, value, "must not be greater than 100%"))
	}

	return errs
}

// pdbDeleted is the Status a PDB delete answers.
func pdbDeleted() *Result {
	return &Result{Object: &metav1.Status{
		TypeMeta: metav1.TypeMeta{Kind: kindStatus, APIVersion: apiVersionV1}, Status: metav1.StatusSuccess,
	}}
}

// listPDBs lists one namespace, or every namespace when namespace is "".
func (s *ClusterState) listPDBs(req *Request, namespace string) (*Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	items := make([]policyv1.PodDisruptionBudget, 0, len(s.pdbs))

	for _, pdb := range s.pdbs {
		if namespace == "" || pdb.Namespace == namespace {
			s.refreshPDBStatusLocked(pdb)
			items = append(items, *pdb.DeepCopy())
		}
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].Namespace != items[j].Namespace {
			return items[i].Namespace < items[j].Namespace
		}

		return items[i].Name < items[j].Name
	})

	items, cont, err := typedPage(s, items, req)
	if err != nil {
		return nil, err
	}

	return s.typedList(&policyv1.PodDisruptionBudgetList{
		TypeMeta: metav1.TypeMeta{APIVersion: "policy/v1", Kind: "PodDisruptionBudgetList"},
		ListMeta: metav1.ListMeta{Continue: cont},
		Items:    items,
	}), nil
}
