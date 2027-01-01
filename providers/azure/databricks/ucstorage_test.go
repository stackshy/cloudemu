package databricks

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

func TestUpdateStorageCredential(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	fillCatalog(t, m, "")

	name, comment, readOnly := "k2", "new", true

	c, err := m.UpdateStorageCredential(ctx, "", "k", driver.StorageCredentialUpdate{
		NewName: &name, Comment: &comment, ReadOnly: &readOnly, AzureServicePrincipal: json.RawMessage(`{"application_id":"a"}`),
	})
	requireNoError(t, err)
	assertEqual(t, 0, len(c.AzureManagedIdentity))
	assertEqual(t, true, c.ReadOnly)

	// The location follows the credential to its new name.
	l, err := m.GetExternalLocation(ctx, "", "l")
	requireNoError(t, err)
	assertEqual(t, name, l.CredentialName)

	_, err = m.CreateStorageCredential(ctx, "", driver.StorageCredentialConfig{Name: "k"})
	requireNoError(t, err)

	_, err = m.UpdateStorageCredential(ctx, "", "k", driver.StorageCredentialUpdate{NewName: &name})
	assertEqual(t, true, errors.IsAlreadyExists(err))

	requireNoError(t, m.DeleteStorageCredential(ctx, "", name, true))
	assertEqual(t, true, errors.IsNotFound(m.DeleteStorageCredential(ctx, "", name, true)))
}

func TestUpdateExternalLocation(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	fillCatalog(t, m, "")

	name, url, unknown := "l2", "abfss://y", "x"

	l, err := m.UpdateExternalLocation(ctx, "", "l", driver.ExternalLocationUpdate{NewName: &name, URL: &url})
	requireNoError(t, err)
	assertEqual(t, url, l.URL)

	_, err = m.UpdateExternalLocation(ctx, "", name, driver.ExternalLocationUpdate{CredentialName: &unknown})
	assertEqual(t, true, errors.IsNotFound(err))
	assertEqual(t, true, errors.IsNotFound(m.DeleteExternalLocation(ctx, "", "l")))

	list, err := m.ListExternalLocations(ctx, "")
	requireNoError(t, err)
	assertEqual(t, 1, len(list))

	for _, cfg := range []driver.ExternalLocationConfig{{}, {Name: "a"}, {Name: "a", URL: "u"}} {
		_, err = m.CreateExternalLocation(ctx, "", cfg)
		assertEqual(t, true, errors.IsInvalidArgument(err))
	}
}

func TestUpdateVolume(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	fillCatalog(t, m, "")

	name, comment := "w", "new"

	v, err := m.UpdateVolume(ctx, "", "c.s.v", driver.VolumeUpdate{NewName: &name, Comment: &comment})
	requireNoError(t, err)
	assertEqual(t, "c.s.w", v.FullName())
	assertEqual(t, "MANAGED", v.VolumeType)

	list, err := m.ListVolumes(ctx, "", "c", "s")
	requireNoError(t, err)
	assertEqual(t, 1, len(list))
	assertEqual(t, v.ID, list[0].ID)

	_, err = m.CreateVolume(ctx, "", driver.VolumeConfig{Name: name, CatalogName: "c", SchemaName: "s"})
	assertEqual(t, true, errors.IsAlreadyExists(err))
	requireNoError(t, m.DeleteVolume(ctx, "", "c.s.w"))
	assertEqual(t, true, errors.IsNotFound(m.DeleteVolume(ctx, "", "c.s.w")))
}
