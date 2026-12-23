package backup

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

// Wire values of a finished and an unfinished restore job's PercentDone.
const (
	restorePercentDone = "100.00%"
	restorePercentNone = "0.00%"
)

func (h *Handler) startRestoreJob(w http.ResponseWriter, r *http.Request, _ params) {
	var req struct {
		RecoveryPointArn                 string            `json:"RecoveryPointArn"`
		Metadata                         map[string]string `json:"Metadata"`
		IamRoleArn                       string            `json:"IamRoleArn"`
		IdempotencyToken                 string            `json:"IdempotencyToken"`
		ResourceType                     string            `json:"ResourceType"`
		CopySourceTagsToRestoredResource bool              `json:"CopySourceTagsToRestoredResource"`
	}

	if !decodeBody(w, r, &req) {
		return
	}

	j, err := h.backup.StartRestoreJob(r.Context(), &driver.StartRestoreJobInput{
		RecoveryPointArn:       req.RecoveryPointArn,
		Metadata:               req.Metadata,
		IamRoleArn:             req.IamRoleArn,
		IdempotencyToken:       req.IdempotencyToken,
		ResourceType:           req.ResourceType,
		CopySourceTagsToTarget: req.CopySourceTagsToRestoredResource,
	})
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, map[string]any{fieldRestoreJobID: j.RestoreJobID})
}

func restoreJobBody(j *driver.RestoreJob) map[string]any {
	body := map[string]any{
		fieldAccountID:              accountOf(j.BackupVaultArn),
		fieldRestoreJobID:           j.RestoreJobID,
		fieldRecoveryPointArn:       j.RecoveryPointArn,
		"RecoveryPointCreationDate": epochSeconds(j.RecoveryPointCreationDate),
		"SourceResourceArn":         j.SourceResourceArn,
		fieldBackupVaultArn:         j.BackupVaultArn,
		fieldResourceType:           j.ResourceType,
		fieldBackupSizeInBytes:      j.BackupSizeInBytes,
		fieldStatus:                 j.Status,
		fieldPercentDone:            restorePercentNone,
		fieldIsParent:               false,
		fieldCreationDate:           epochSeconds(j.CreationDate),
	}

	putString(body, fieldIamRoleArn, j.IamRoleArn)
	putString(body, "CreatedResourceArn", j.CreatedResourceArn)
	putString(body, "StatusMessage", j.StatusMessage)
	putTime(body, "CompletionDate", j.CompletionDate)

	if j.Status == driver.StateCompleted {
		body[fieldPercentDone] = restorePercentDone
	}

	return body
}

func (h *Handler) describeRestoreJob(w http.ResponseWriter, r *http.Request, p params) {
	j, err := h.backup.DescribeRestoreJob(r.Context(), p[0])
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, restoreJobBody(j))
}

func (h *Handler) getRestoreJobMetadata(w http.ResponseWriter, r *http.Request, p params) {
	metadata, err := h.backup.GetRestoreJobMetadata(r.Context(), p[0])
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, map[string]any{fieldRestoreJobID: p[0], "Metadata": metadata})
}

func (h *Handler) listRestoreJobs(w http.ResponseWriter, r *http.Request, _ params) {
	f, ok := jobFilter(w, r, "status")
	if !ok {
		return
	}

	serveList(w, r, keyMaxResults, keyNextToken, func(page driver.Page) (map[string]any, string, error) {
		jobs, next, err := h.backup.ListRestoreJobs(r.Context(), f, page)

		return wireList("RestoreJobs", jobs, restoreJobBody), next, err
	})
}

func (h *Handler) listResourceRestoreJobs(w http.ResponseWriter, r *http.Request, p params) {
	f, ok := jobFilter(w, r, "status")
	if !ok {
		return
	}

	f.ResourceArn = p[0]

	serveList(w, r, keyMaxResults, keyNextToken, func(page driver.Page) (map[string]any, string, error) {
		jobs, next, err := h.backup.ListRestoreJobsByProtectedResource(r.Context(), f, page)

		return wireList("RestoreJobs", jobs, restoreJobBody), next, err
	})
}
