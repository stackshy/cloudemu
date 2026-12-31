package backup

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

// managedMarker is part of the ARN of a recovery point AWS Backup fully manages.
const managedMarker = ":recovery-point:"

func (h *Handler) startBackupJob(w http.ResponseWriter, r *http.Request, _ params) {
	var req struct {
		BackupVaultName       string            `json:"BackupVaultName"`
		ResourceArn           string            `json:"ResourceArn"`
		IamRoleArn            string            `json:"IamRoleArn"`
		IdempotencyToken      string            `json:"IdempotencyToken"`
		StartWindowMinutes    *int64            `json:"StartWindowMinutes"`
		CompleteWindowMinutes *int64            `json:"CompleteWindowMinutes"`
		Lifecycle             *lifecycleJSON    `json:"Lifecycle"`
		RecoveryPointTags     map[string]string `json:"RecoveryPointTags"`
		BackupOptions         map[string]string `json:"BackupOptions"`
		Index                 string            `json:"Index"`
		AirGappedVaultArn     string            `json:"LogicallyAirGappedBackupVaultArn"`
	}

	if !decodeBody(w, r, &req) {
		return
	}

	j, err := h.backup.StartBackupJob(r.Context(), &driver.StartBackupJobInput{
		BackupVaultName:       req.BackupVaultName,
		ResourceArn:           req.ResourceArn,
		IamRoleArn:            req.IamRoleArn,
		IdempotencyToken:      req.IdempotencyToken,
		StartWindowMinutes:    req.StartWindowMinutes,
		CompleteWindowMinutes: req.CompleteWindowMinutes,
		Lifecycle:             fromLifecycle(req.Lifecycle),
		RecoveryPointTags:     req.RecoveryPointTags,
		BackupOptions:         req.BackupOptions,
		Index:                 req.Index,

		LogicallyAirGappedBackupVaultArn: req.AirGappedVaultArn,
	})
	if err != nil {
		writeErr(w, err)

		return
	}

	body := map[string]any{fieldBackupJobID: j.BackupJobID, fieldCreationDate: epochSeconds(j.CreationDate), fieldIsParent: false}

	// Only fully managed resource types report the recovery point right away.
	if strings.Contains(j.RecoveryPointArn, managedMarker) {
		body[fieldRecoveryPointArn] = j.RecoveryPointArn
	}

	writeJSON(w, body)
}

func backupJobBody(j *driver.BackupJob) map[string]any {
	body := map[string]any{
		fieldAccountID:           accountOf(j.BackupVaultArn),
		fieldBackupJobID:         j.BackupJobID,
		fieldBackupVaultName:     j.BackupVaultName,
		fieldBackupVaultArn:      j.BackupVaultArn,
		fieldVaultType:           vaultTypeBackup,
		fieldResourceArn:         j.ResourceArn,
		fieldResourceType:        j.ResourceType,
		fieldIamRoleArn:          j.IamRoleArn,
		fieldState:               j.State,
		fieldPercentDone:         strconv.FormatFloat(j.PercentDone, 'f', 1, 64),
		fieldIsParent:            false,
		fieldIsEncrypted:         j.IsEncrypted,
		fieldCreationDate:        epochSeconds(j.CreationDate),
		"StartBy":                epochSeconds(j.StartBy),
		"ExpectedCompletionDate": epochSeconds(j.ExpectedCompletion),
	}

	putString(body, fieldRecoveryPointArn, j.RecoveryPointArn)
	putString(body, "ResourceName", j.ResourceName)
	putString(body, "EncryptionKeyArn", j.EncryptionKeyArn)
	putString(body, "StatusMessage", j.StatusMessage)
	putString(body, "MessageCategory", j.MessageCategory)
	putTime(body, "InitiationDate", j.InitiationDate)
	putTime(body, "CompletionDate", j.CompletionDate)
	putLifecycle(body, "RecoveryPointLifecycle", j.Lifecycle)

	if len(j.BackupOptions) > 0 {
		body["BackupOptions"] = j.BackupOptions
	}

	if j.State == driver.StateCompleted {
		body[fieldBackupSizeInBytes] = j.BackupSizeInBytes
	}

	return body
}

func (h *Handler) describeBackupJob(w http.ResponseWriter, r *http.Request, p params) {
	j, err := h.backup.DescribeBackupJob(r.Context(), p[0])
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, backupJobBody(j))
}

func (h *Handler) listBackupJobs(w http.ResponseWriter, r *http.Request, _ params) {
	f, ok := jobFilter(w, r, "state")
	if !ok {
		return
	}

	serveList(w, r, keyMaxResults, keyNextToken, func(page driver.Page) (map[string]any, string, error) {
		jobs, next, err := h.backup.ListBackupJobs(r.Context(), f, page)

		return wireList("BackupJobs", jobs, backupJobBody), next, err
	})
}

func (h *Handler) stopBackupJob(w http.ResponseWriter, r *http.Request, p params) {
	if err := h.backup.StopBackupJob(r.Context(), p[0]); err != nil {
		writeErr(w, err)

		return
	}

	writeEmpty(w)
}
