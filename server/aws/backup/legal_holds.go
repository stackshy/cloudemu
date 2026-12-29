package backup

import (
	"net/http"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

type dateRangeJSON struct {
	FromDate *float64 `json:"FromDate"`
	ToDate   *float64 `json:"ToDate"`
}

type pointSelectionJSON struct {
	VaultNames          []string       `json:"VaultNames,omitempty"`
	ResourceIdentifiers []string       `json:"ResourceIdentifiers,omitempty"`
	DateRange           *dateRangeJSON `json:"DateRange,omitempty"`
}

func fromPointSelection(w http.ResponseWriter, in *pointSelectionJSON) (*driver.RecoveryPointSelection, bool) {
	if in == nil {
		return nil, true
	}

	out := &driver.RecoveryPointSelection{VaultNames: in.VaultNames, ResourceIdentifiers: in.ResourceIdentifiers}

	if in.DateRange == nil {
		return out, true
	}

	if in.DateRange.FromDate == nil || in.DateRange.ToDate == nil {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.ExMissingParameter, "DateRange requires FromDate and ToDate"))

		return nil, false
	}

	from, to := fromEpoch(*in.DateRange.FromDate), fromEpoch(*in.DateRange.ToDate)
	out.FromDate, out.ToDate = &from, &to

	return out, true
}

func fromEpoch(secs float64) time.Time { return time.UnixMilli(int64(secs * millisPerSecond)).UTC() }

func toPointSelection(in *driver.RecoveryPointSelection) *pointSelectionJSON {
	out := &pointSelectionJSON{VaultNames: in.VaultNames, ResourceIdentifiers: in.ResourceIdentifiers}

	if in.FromDate != nil && in.ToDate != nil {
		out.DateRange = &dateRangeJSON{FromDate: epochSeconds(*in.FromDate), ToDate: epochSeconds(*in.ToDate)}
	}

	return out
}

func (h *Handler) createLegalHold(w http.ResponseWriter, r *http.Request, _ params) {
	var req struct {
		Title                  string              `json:"Title"`
		Description            string              `json:"Description"`
		IdempotencyToken       string              `json:"IdempotencyToken"`
		RecoveryPointSelection *pointSelectionJSON `json:"RecoveryPointSelection"`
		Tags                   map[string]string   `json:"Tags"`
	}

	if !decodeBody(w, r, &req) {
		return
	}

	selection, ok := fromPointSelection(w, req.RecoveryPointSelection)
	if !ok {
		return
	}

	hold, err := h.backup.CreateLegalHold(r.Context(), &driver.LegalHold{
		Title: req.Title, Description: req.Description, IdempotencyToken: req.IdempotencyToken, Selection: selection, Tags: req.Tags,
	})
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, fullLegalHoldBody(hold))
}

// legalHoldBody is an entry of ListLegalHolds.
func legalHoldBody(l *driver.LegalHold) map[string]any {
	body := map[string]any{
		"LegalHoldId":     l.ID,
		"LegalHoldArn":    l.Arn,
		"Title":           l.Title,
		"Description":     l.Description,
		fieldStatus:       l.Status,
		fieldCreationDate: epochSeconds(l.CreationDate),
	}
	putTime(body, "CancellationDate", l.CancellationDate)

	return body
}

func fullLegalHoldBody(l *driver.LegalHold) map[string]any {
	body := legalHoldBody(l)
	putString(body, "CancelDescription", l.CancelDescription)
	putTime(body, "RetainRecordUntil", l.RetainRecordUntil)

	if l.Selection != nil {
		body["RecoveryPointSelection"] = toPointSelection(l.Selection)
	}

	return body
}

func (h *Handler) getLegalHold(w http.ResponseWriter, r *http.Request, p params) {
	hold, err := h.backup.GetLegalHold(r.Context(), p[0])
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, fullLegalHoldBody(hold))
}

func (h *Handler) cancelLegalHold(w http.ResponseWriter, r *http.Request, p params) {
	days, ok := optionalInt64(w, r, "retainRecordInDays")
	if !ok {
		return
	}

	if err := h.backup.CancelLegalHold(r.Context(), p[0], r.URL.Query().Get("cancelDescription"), days); err != nil {
		writeErr(w, err)

		return
	}

	writeStatus(w, http.StatusCreated, struct{}{})
}

func (h *Handler) listLegalHolds(w http.ResponseWriter, r *http.Request, _ params) {
	serveList(w, r, keyMaxResults, keyNextToken, func(page driver.Page) (map[string]any, string, error) {
		holds, next, err := h.backup.ListLegalHolds(r.Context(), page)

		return wireList("LegalHolds", holds, legalHoldBody), next, err
	})
}

func (h *Handler) listLegalHoldRecoveryPoints(w http.ResponseWriter, r *http.Request, p params) {
	serveList(w, r, keyMaxResults, keyNextToken, func(page driver.Page) (map[string]any, string, error) {
		points, next, err := h.backup.ListRecoveryPointsByLegalHold(r.Context(), p[0], page)

		return wireList("RecoveryPoints", points, func(rp *driver.RecoveryPoint) map[string]any {
			return map[string]any{
				fieldRecoveryPointArn: rp.RecoveryPointArn, fieldResourceArn: rp.ResourceArn,
				fieldResourceType: rp.ResourceType, fieldBackupVaultName: rp.BackupVaultName,
			}
		}), next, err
	})
}
