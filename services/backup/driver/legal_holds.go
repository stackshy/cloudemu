package driver

import (
	"context"
	"time"
)

// Legal hold statuses the emulator reports.
const (
	LegalHoldActive   = "ACTIVE"
	LegalHoldCanceled = "CANCELED"
)

// RecoveryPointSelection picks the recovery points a legal hold covers. The
// members combine: a recovery point must match every one that is set.
type RecoveryPointSelection struct {
	VaultNames          []string   `json:"vaultNames,omitempty"`
	ResourceIdentifiers []string   `json:"resourceIdentifiers,omitempty"`
	FromDate            *time.Time `json:"fromDate,omitempty"`
	ToDate              *time.Time `json:"toDate,omitempty"`
}

// LegalHold prevents the recovery points it covers from being deleted while it
// is active.
type LegalHold struct {
	ID                string                  `json:"id"`
	Arn               string                  `json:"arn"`
	Title             string                  `json:"title"`
	Description       string                  `json:"description"`
	Status            string                  `json:"status"`
	Selection         *RecoveryPointSelection `json:"selection,omitempty"`
	IdempotencyToken  string                  `json:"idempotencyToken,omitempty"`
	CancelDescription string                  `json:"cancelDescription,omitempty"`
	CreationDate      time.Time               `json:"creationDate"`
	CancellationDate  *time.Time              `json:"cancellationDate,omitempty"`
	RetainRecordUntil *time.Time              `json:"retainRecordUntil,omitempty"`
	Tags              map[string]string       `json:"tags,omitempty"`
}

// LegalHolds is the legal hold surface.
type LegalHolds interface {
	CreateLegalHold(ctx context.Context, in *LegalHold) (*LegalHold, error)
	GetLegalHold(ctx context.Context, id string) (*LegalHold, error)
	// CancelLegalHold releases a hold.
	// retainRecordInDays, when set, is how long its record stays readable.
	CancelLegalHold(ctx context.Context, id, description string, retainRecordInDays *int64) error
	ListLegalHolds(ctx context.Context, page Page) (holds []*LegalHold, nextToken string, err error)
	ListRecoveryPointsByLegalHold(ctx context.Context, id string, page Page) (points []*RecoveryPoint, nextToken string, err error)
}
