package backup

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

func calculatedLifecycle(p *driver.RecoveryPoint) map[string]any {
	out := map[string]any{}
	putTime(out, "MoveToColdStorageAt", p.MoveToColdStorageAt)
	putTime(out, "DeleteAt", p.DeleteAt)

	return out
}

func putCalculatedLifecycle(body map[string]any, p *driver.RecoveryPoint) {
	if c := calculatedLifecycle(p); len(c) > 0 {
		body["CalculatedLifecycle"] = c
	}
}

// vaultPointBody is an entry of ListRecoveryPointsByBackupVault, and all but
// the storage class of DescribeRecoveryPoint.
func vaultPointBody(p *driver.RecoveryPoint) map[string]any {
	body := map[string]any{
		fieldRecoveryPointArn:  p.RecoveryPointArn,
		fieldBackupVaultName:   p.BackupVaultName,
		fieldBackupVaultArn:    p.BackupVaultArn,
		fieldVaultType:         vaultTypeBackup,
		fieldResourceArn:       p.ResourceArn,
		fieldResourceType:      p.ResourceType,
		fieldStatus:            p.Status,
		fieldCreationDate:      epochSeconds(p.CreationDate),
		"InitiationDate":       epochSeconds(p.CreationDate),
		fieldBackupSizeInBytes: p.BackupSizeInBytes,
		fieldIsEncrypted:       p.IsEncrypted,
		fieldIsParent:          false,
	}

	putString(body, "SourceBackupVaultArn", p.SourceBackupVaultArn)
	putString(body, "ResourceName", p.ResourceName)
	putString(body, fieldIamRoleArn, p.IamRoleArn)
	putString(body, "EncryptionKeyArn", p.EncryptionKeyArn)
	putTime(body, "LastRestoreTime", p.LastRestoreTime)
	putLifecycle(body, "Lifecycle", p.Lifecycle)
	putCalculatedLifecycle(body, p)

	if p.Status != driver.RecoveryPointCreating {
		body["CompletionDate"] = epochSeconds(p.CompletionDate)
	}

	return body
}

func (h *Handler) describeRecoveryPoint(w http.ResponseWriter, r *http.Request, p params) {
	rp, err := h.backup.DescribeRecoveryPoint(r.Context(), p[0], p[1])
	if err != nil {
		writeErr(w, err)

		return
	}

	body := vaultPointBody(rp)
	body["StorageClass"] = rp.StorageClass
	writeJSON(w, body)
}

func (h *Handler) deleteRecoveryPoint(w http.ResponseWriter, r *http.Request, p params) {
	if err := h.backup.DeleteRecoveryPoint(r.Context(), p[0], p[1]); err != nil {
		writeErr(w, err)

		return
	}

	writeEmpty(w)
}

func (h *Handler) updateRecoveryPointLifecycle(w http.ResponseWriter, r *http.Request, p params) {
	var req struct {
		Lifecycle *lifecycleJSON `json:"Lifecycle"`
	}

	if !decodeBody(w, r, &req) {
		return
	}

	rp, err := h.backup.UpdateRecoveryPointLifecycle(r.Context(), p[0], p[1], fromLifecycle(req.Lifecycle))
	if err != nil {
		writeErr(w, err)

		return
	}

	body := map[string]any{fieldBackupVaultArn: rp.BackupVaultArn, fieldRecoveryPointArn: rp.RecoveryPointArn}
	putLifecycle(body, "Lifecycle", rp.Lifecycle)
	putCalculatedLifecycle(body, rp)
	writeJSON(w, body)
}

func (h *Handler) getRestoreMetadata(w http.ResponseWriter, r *http.Request, p params) {
	rp, err := h.backup.GetRecoveryPointRestoreMetadata(r.Context(), p[0], p[1])
	if err != nil {
		writeErr(w, err)

		return
	}

	metadata := rp.RestoreMetadata
	if metadata == nil {
		metadata = map[string]string{}
	}

	writeJSON(w, map[string]any{
		fieldBackupVaultArn:   rp.BackupVaultArn,
		fieldRecoveryPointArn: rp.RecoveryPointArn,
		"RestoreMetadata":     metadata,
		fieldResourceType:     rp.ResourceType,
	})
}

func (h *Handler) listVaultRecoveryPoints(w http.ResponseWriter, r *http.Request, p params) {
	q := r.URL.Query()
	times := timeParams{query: q}
	f := &driver.RecoveryPointFilter{
		ResourceArn:    q.Get("resourceArn"),
		ResourceType:   q.Get("resourceType"),
		BackupPlanID:   q.Get("backupPlanId"),
		ParentArn:      q.Get("parentRecoveryPointArn"),
		VaultAccountID: q.Get("backupVaultAccountId"),
		CreatedAfter:   times.get("createdAfter"),
		CreatedBefore:  times.get("createdBefore"),
	}

	if !checkTimes(w, &times) {
		return
	}

	serveList(w, r, keyMaxResults, keyNextToken, func(page driver.Page) (map[string]any, string, error) {
		points, next, err := h.backup.ListRecoveryPointsByBackupVault(r.Context(), p[0], f, page)

		return wireList("RecoveryPoints", points, vaultPointBody), next, err
	})
}

const (
	typeEC2 = "EC2"
	typeEFS = "EFS"
)

func resourcePointBody(p *driver.RecoveryPoint) map[string]any {
	body := map[string]any{
		fieldRecoveryPointArn: p.RecoveryPointArn,
		fieldVaultType:        vaultTypeBackup,
		fieldStatus:           p.Status,
		fieldCreationDate:     epochSeconds(p.CreationDate),
		"BackupSizeBytes":     p.BackupSizeInBytes,
		fieldIsParent:         false,
	}

	// AWS names the vault in this list only for these two types.
	if p.ResourceType == typeEC2 || p.ResourceType == typeEFS {
		body[fieldBackupVaultName] = p.BackupVaultName
	}

	putString(body, "ResourceName", p.ResourceName)
	putString(body, "EncryptionKeyArn", p.EncryptionKeyArn)

	return body
}

func (h *Handler) listResourceRecoveryPoints(w http.ResponseWriter, r *http.Request, p params) {
	serveList(w, r, keyMaxResults, keyNextToken, func(page driver.Page) (map[string]any, string, error) {
		points, next, err := h.backup.ListRecoveryPointsByResource(r.Context(), p[0], page)

		return wireList("RecoveryPoints", points, resourcePointBody), next, err
	})
}

func (h *Handler) getSupportedResourceTypes(w http.ResponseWriter, r *http.Request, _ params) {
	types, err := h.backup.GetSupportedResourceTypes(r.Context())
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, map[string]any{"ResourceTypes": types})
}

func protectedResourceBody(p *driver.ProtectedResource) map[string]any {
	body := map[string]any{
		fieldResourceArn:       p.ResourceArn,
		fieldResourceType:      p.ResourceType,
		"LastBackupTime":       epochSeconds(p.LastBackupTime),
		"LastBackupVaultArn":   p.LastBackupVaultArn,
		"LastRecoveryPointArn": p.LastRecoveryPointArn,
	}
	putString(body, "ResourceName", p.ResourceName)

	return body
}

func (h *Handler) listProtectedResources(w http.ResponseWriter, r *http.Request, _ params) {
	serveList(w, r, keyMaxResults, keyNextToken, func(page driver.Page) (map[string]any, string, error) {
		resources, next, err := h.backup.ListProtectedResources(r.Context(), page)

		return wireList("Results", resources, protectedResourceBody), next, err
	})
}

func (h *Handler) listVaultProtectedResources(w http.ResponseWriter, r *http.Request, p params) {
	serveList(w, r, keyMaxResults, keyNextToken, func(page driver.Page) (map[string]any, string, error) {
		resources, next, err := h.backup.ListProtectedResourcesByBackupVault(r.Context(), p[0], page)

		return wireList("Results", resources, protectedResourceBody), next, err
	})
}

func (h *Handler) describeProtectedResource(w http.ResponseWriter, r *http.Request, p params) {
	res, err := h.backup.DescribeProtectedResource(r.Context(), p[0])
	if err != nil {
		writeErr(w, err)

		return
	}

	body := protectedResourceBody(res)
	putTime(body, "LatestRestoreJobCreationDate", &res.LatestRestoreJobCreationDate)
	putTime(body, "LatestRestoreRecoveryPointCreationDate", &res.LatestRestoreRecoveryPointCreationDate)

	if m := res.LatestRestoreExecutionTimeMinutes; m != nil {
		body["LatestRestoreExecutionTimeMinutes"] = *m
	}

	writeJSON(w, body)
}
