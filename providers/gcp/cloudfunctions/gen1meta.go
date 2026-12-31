package cloudfunctions

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// PutGen1Metadata implements driver.GCPFunctions.
//
//cloudemu:operation lro
//nolint:gocritic // hugeParam: the metadata is a value like every other driver input.
func (m *Mock) PutGen1Metadata(_ context.Context, name string, meta driver.Gen1Metadata) error {
	id, err := parseFunctionID(name)
	if err != nil {
		return err
	}

	m.gen1.Set(name, firstGen1(meta.Clone(), name, id.project))

	return nil
}

// BumpGen1Metadata implements driver.GCPFunctions. A function without metadata
// counts as deployed once, so its first bump is version 2.
//
//cloudemu:operation lro
//nolint:gocritic // hugeParam: the metadata is a value like every other driver input.
func (m *Mock) BumpGen1Metadata(_ context.Context, name string, meta driver.Gen1Metadata, mask []string) error {
	id, err := parseFunctionID(name)
	if err != nil {
		return err
	}

	m.gen1.SetIfAbsent(name, firstGen1(driver.Gen1Metadata{}, name, id.project))

	patch := meta.Clone()

	m.gen1.Update(name, func(cur driver.Gen1Metadata) driver.Gen1Metadata {
		mergeGen1(&cur, &patch, newUpdateMask(mask))

		cur.Version++
		cur.BuildID = newBuildID()

		return cur
	})

	return nil
}

// DeleteGen1Metadata implements driver.GCPFunctions.
//
//cloudemu:operation lro
func (m *Mock) DeleteGen1Metadata(_ context.Context, name string) error {
	m.gen1.Delete(name)

	return nil
}

// Gen1Metadata implements driver.GCPFunctions.
func (m *Mock) Gen1Metadata(_ context.Context, name string) (*driver.Gen1Metadata, error) {
	id, err := parseFunctionID(name)
	if err != nil {
		return nil, err
	}

	meta, ok := m.gen1.Get(name)
	if !ok {
		meta = firstGen1(driver.Gen1Metadata{}, name, id.project)
	}

	meta = meta.Clone()

	return &meta, nil
}

// ListGen1Metadata implements driver.GCPFunctions.
func (m *Mock) ListGen1Metadata(_ context.Context) ([]driver.Gen1Metadata, error) {
	out := m.gen1.SortedValues()
	for i := range out {
		out[i] = out[i].Clone()
	}

	return out, nil
}

// firstGen1 is meta as the first deploy of a function in project stores it.
//
//nolint:gocritic // hugeParam: works on its own copy.
func firstGen1(meta driver.Gen1Metadata, name, project string) driver.Gen1Metadata {
	meta.Name, meta.Version, meta.BuildID = name, 1, newBuildID()

	// 1st gen functions run as the App Engine default service account.
	setDefault(&meta.ServiceAccountEmail, project+"@appspot.gserviceaccount.com")
	setDefault(&meta.IngressSettings, defaultIngress)
	setDefault(&meta.DockerRegistry, defaultDockerRegistry)

	return meta
}

func newBuildID() string { return "build-" + randomToken() }
