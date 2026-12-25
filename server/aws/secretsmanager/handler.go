// Package secretsmanager implements the AWS Secrets Manager JSON-RPC protocol
// as a server.Handler. Point the real aws-sdk-go-v2 Secrets Manager client at
// a Server registered with this handler and secret/version operations work
// against an in-memory secrets driver.
//
// Secrets Manager uses the AWS JSON 1.1 wire shape (POST + JSON body,
// dispatched on the X-Amz-Target header), the same family as DynamoDB and ECR.
package secretsmanager

import (
	"context"
	"errors"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

const targetPrefix = "secretsmanager."

// secretMutator is the AWS-specific UpdateSecret + tagging surface. These are
// not part of the portable Secrets driver (Azure Key Vault and GCP Secret
// Manager also implement it), so the handler type-asserts for them rather than
// widening the shared interface.
type secretMutator interface {
	UpdateSecret(ctx context.Context, name, description string, value []byte) (*secretsdriver.SecretInfo, string, error)
	TagSecret(ctx context.Context, name string, tags map[string]string) error
	UntagSecret(ctx context.Context, name string, keys []string) error
}

// secretStager is the AWS-specific staging/rotation/soft-delete surface the
// handler type-asserts for (implemented by the AWS provider), keeping the
// portable Secrets driver minimal so Azure/GCP are unaffected.
type secretStager interface {
	MarkVersionBinary(ctx context.Context, name, versionID string) error
	GetSecretValueStage(ctx context.Context, name, versionID, stage string) (*secretsdriver.SecretVersion, error)
	SecretVersionStages(ctx context.Context, name string) (map[string][]string, error)
	SecretDeletionDate(ctx context.Context, name string) (string, bool)
	SecretMetadata(ctx context.Context, name string) (*secretsdriver.SecretInfo, error)
	SecretRotationDetails(ctx context.Context, name string) (*secretsdriver.SecretRotationInfo, error)
	DeleteSecretWithOptions(
		ctx context.Context, name string, recoveryWindow *int64, force bool,
	) (*secretsdriver.SecretInfo, string, error)
	RestoreSecret(ctx context.Context, name string) (*secretsdriver.SecretInfo, error)
	RotateSecret(
		ctx context.Context, name, rotationLambdaARN string, rules secretsdriver.SecretRotationRules, rotateImmediately bool,
	) (*secretsdriver.SecretVersion, error)
	CancelRotateSecret(ctx context.Context, name string) (*secretsdriver.SecretInfo, string, error)
	PutSecretValueStaged(
		ctx context.Context, name string, value []byte, clientRequestToken string, versionStages []string,
	) (*secretsdriver.SecretVersion, error)
	UpdateSecretVersionStage(
		ctx context.Context, name, versionStage, removeFrom, moveTo string,
	) (*secretsdriver.SecretInfo, error)
}

// secretPolicyManager is the AWS-specific resource-based-policy surface the
// handler type-asserts for (implemented by the AWS provider), keeping the
// portable Secrets driver minimal so Azure/GCP are unaffected.
type secretPolicyManager interface {
	PutResourcePolicy(ctx context.Context, name, policy string) (*secretsdriver.SecretInfo, error)
	GetResourcePolicy(ctx context.Context, name string) (*secretsdriver.SecretInfo, string, error)
	DeleteResourcePolicy(ctx context.Context, name string) (*secretsdriver.SecretInfo, error)
}

// secretReplicator is the AWS-specific multi-Region
// replication surface the handler type-asserts for (implemented by the
// AWS provider), keeping the portable Secrets driver minimal.
type secretReplicator interface {
	ReplicateSecretToRegions(
		ctx context.Context, name string, regions []secretsdriver.SecretReplicaRegion, forceOverwrite bool,
	) (*secretsdriver.SecretInfo, error)
	RemoveRegionsFromReplication(ctx context.Context, name string, regions []string) (*secretsdriver.SecretInfo, error)
	StopReplicationToReplica(ctx context.Context, name string) (*secretsdriver.SecretInfo, error)
}

// Handler serves Secrets Manager JSON-RPC requests against a Secrets driver.
type Handler struct {
	secrets secretsdriver.Secrets
	routes  map[string]http.HandlerFunc
}

// New returns a Secrets Manager handler backed by s.
func New(s secretsdriver.Secrets) *Handler {
	h := &Handler{secrets: s}
	h.routes = map[string]http.HandlerFunc{
		"CreateSecret":                 h.createSecret,
		"DeleteSecret":                 h.deleteSecret,
		"DescribeSecret":               h.describeSecret,
		"GetResourcePolicy":            h.getResourcePolicy,
		"PutResourcePolicy":            h.putResourcePolicy,
		"DeleteResourcePolicy":         h.deleteResourcePolicy,
		"ValidateResourcePolicy":       h.validateResourcePolicy,
		"ListSecrets":                  h.listSecrets,
		"GetSecretValue":               h.getSecretValue,
		"BatchGetSecretValue":          h.batchGetSecretValue,
		"PutSecretValue":               h.putSecretValue,
		"ListSecretVersionIds":         h.listSecretVersionIDs,
		"UpdateSecret":                 h.updateSecret,
		"UpdateSecretVersionStage":     h.updateSecretVersionStage,
		"RestoreSecret":                h.restoreSecret,
		"ReplicateSecretToRegions":     h.replicateSecretToRegions,
		"RemoveRegionsFromReplication": h.removeRegionsFromReplication,
		"StopReplicationToReplica":     h.stopReplicationToReplica,
		"RotateSecret":                 h.rotateSecret,
		"CancelRotateSecret":           h.cancelRotateSecret,
		"GetRandomPassword":            h.getRandomPassword,
		"TagResource":                  h.tagResource,
		"UntagResource":                h.untagResource,
	}

	return h
}

// Matches returns true for Secrets Manager-shaped requests, identified by an
// X-Amz-Target header of "secretsmanager.<Operation>".
func (*Handler) Matches(r *http.Request) bool {
	return strings.HasPrefix(r.Header.Get("X-Amz-Target"), targetPrefix)
}

// signingName is the SigV4 signing name of the service.
const signingName = "secretsmanager"

// Routes declares the X-Amz-Target prefix of the service's JSON protocol.
func (*Handler) Routes() []server.Route {
	return []server.Route{{Service: signingName, Match: server.Match{TargetPrefix: targetPrefix}}}
}

// ServeHTTP dispatches Secrets Manager operations based on X-Amz-Target.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	op := strings.TrimPrefix(r.Header.Get("X-Amz-Target"), targetPrefix)

	if fn, ok := h.routes[op]; ok {
		fn(w, r)

		return
	}

	awsjson.WriteError(w, http.StatusBadRequest,
		"UnknownOperationException", "unknown Secrets Manager operation: "+op)
}

// errNotSupported is returned when the backing driver doesn't implement the
// AWS-specific secretMutator surface. Real deployments always do.
var errNotSupported = cerrors.New(cerrors.Unimplemented, "operation not supported by this backend")

// Real Secrets Manager's fixed messages for KMS seal/unseal failures.
const (
	msgDecryptionFailure = "Secrets Manager can't decrypt the protected secret text using the provided KMS key."
	msgEncryptionFailure = "Secrets Manager can't encrypt the protected secret text using the provided KMS key. " +
		"Check that the KMS key is available, enabled, and not in an invalid state."
)

// writeErr maps canonical cloudemu errors to Secrets Manager JSON error
// responses. Secrets Manager returns errors as HTTP 400 with a "__type" body
// the SDK maps to a typed exception.
func writeErr(w http.ResponseWriter, err error) {
	msg := cerrors.Message(err)

	switch {
	case errors.Is(err, secretsdriver.ErrDecryptionFailure):
		// A secret whose KMS key is disabled/pending deletion can't be read;
		// real Secrets Manager answers the dedicated DecryptionFailure
		// exception, not the generic FailedPrecondition mapping below.
		awsjson.WriteError(w, http.StatusBadRequest, "DecryptionFailure", msgDecryptionFailure)
	case errors.Is(err, secretsdriver.ErrEncryptionFailure):
		awsjson.WriteError(w, http.StatusBadRequest, "EncryptionFailure", msgEncryptionFailure)
	case cerrors.IsNotFound(err):
		awsjson.WriteError(w, http.StatusBadRequest, "ResourceNotFoundException", msg)
	case cerrors.IsAlreadyExists(err):
		awsjson.WriteError(w, http.StatusBadRequest, "ResourceExistsException", msg)
	case cerrors.IsInvalidArgument(err):
		awsjson.WriteError(w, http.StatusBadRequest, "InvalidParameterException", msg)
	case cerrors.IsFailedPrecondition(err):
		awsjson.WriteError(w, http.StatusBadRequest, "InvalidRequestException", msg)
	case cerrors.GetCode(err) == cerrors.ResourceExhausted:
		awsjson.WriteError(w, http.StatusBadRequest, "LimitExceededException", msg)
	default:
		awsjson.WriteError(w, http.StatusInternalServerError, "InternalServiceError", msg)
	}
}

// IAMService returns the IAM service prefix of the operations this handler
// serves.
func (*Handler) IAMService() string { return signingName }
