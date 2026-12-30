package blobstorage

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// storageKeyBytes is the length of a raw Azure storage account key. Real keys
// are 64-byte secrets rendered as base64.
const storageKeyBytes = 64

// Compile-time check that Mock satisfies the optional StorageAccountKeys
// capability the ARM storage-account handler reaches by type assertion.
var _ driver.StorageAccountKeys = (*Mock)(nil)

// ListStorageAccountKeys returns the account's access keys, generating a stable
// key1/key2 pair on first access so a data-plane SharedKeyCredential can be
// built and later matched against a regenerate.
func (m *Mock) ListStorageAccountKeys(_ context.Context, account string) ([]driver.AccountKey, error) {
	if keys, ok := m.accountKeys.Get(account); ok {
		return cloneKeys(keys), nil
	}

	// Of two first calls one pair is kept, and both return it.
	m.accountKeys.SetIfAbsent(account, []driver.AccountKey{m.newAccountKey("key1"), m.newAccountKey("key2")})

	keys, _ := m.accountKeys.Get(account)

	return cloneKeys(keys), nil
}

// RegenerateStorageAccountKey rotates the value of the named key and returns the
// full, updated key list.
func (m *Mock) RegenerateStorageAccountKey(ctx context.Context, account, keyName string) ([]driver.AccountKey, error) {
	if keyName != "key1" && keyName != "key2" {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "invalid key name %q, want key1 or key2", keyName)
	}

	// Ensure a base pair exists before rotating one of them.
	if _, err := m.ListStorageAccountKeys(ctx, account); err != nil {
		return nil, err
	}

	next := m.newAccountKey(keyName)

	var rotated []driver.AccountKey

	m.accountKeys.Update(account, func(keys []driver.AccountKey) []driver.AccountKey {
		rotated = cloneKeys(keys)

		for i := range rotated {
			if rotated[i].KeyName == keyName {
				rotated[i] = next
			}
		}

		return rotated
	})

	return cloneKeys(rotated), nil
}

// newAccountKey mints a fresh access key with a random base64 value.
func (m *Mock) newAccountKey(name string) driver.AccountKey {
	raw := make([]byte, storageKeyBytes)
	_, _ = rand.Read(raw)

	return driver.AccountKey{
		KeyName:      name,
		Value:        base64.StdEncoding.EncodeToString(raw),
		Permissions:  "Full",
		CreationTime: m.opts.Clock.Now().UTC().Format(blobTimeFormat),
	}
}

func cloneKeys(keys []driver.AccountKey) []driver.AccountKey {
	out := make([]driver.AccountKey, len(keys))
	copy(out, keys)

	return out
}

func missingParameter(name string) error {
	return cerrors.NewReason(cerrors.InvalidArgument, reasonMissingParameter, "Required parameter "+name+" is missing (null).")
}

// CheckAccountSAS refuses a request for an account SAS that misses a parameter.
//
//cloudemu:nointercept a check of ListAccountSas; no driver operation
func (*Mock) CheckAccountSAS(req *driver.AzureSASRequest) error {
	switch "" {
	case req.Expiry:
		return missingParameter("signedExpiry")
	case req.Permission:
		return missingParameter("signedPermission")
	case req.ResourceTypes:
		return missingParameter("signedResourceTypes")
	case req.Services:
		return missingParameter("signedServices")
	}

	return nil
}

// CheckServiceSAS refuses a request for a service SAS that misses a parameter.
// A stored access policy may hold the permission and the expiry instead.
//
//cloudemu:nointercept a check of ListServiceSas; no driver operation
func (*Mock) CheckServiceSAS(req *driver.AzureSASRequest) error {
	if req.CanonicalizedResource == "" {
		return missingParameter("canonicalizedResource")
	}

	if req.Identifier == "" && (req.Permission == "" || req.Expiry == "") {
		return cerrors.NewReason(cerrors.InvalidArgument, reasonMissingParameter,
			"signedPermission and signedExpiry are required without a signedIdentifier.")
	}

	return nil
}

// SASKey returns the value of the key named keyToSign, or of key1.
//
//cloudemu:nointercept a pick from the keys ListStorageAccountKeys returned
func (*Mock) SASKey(keys []driver.AccountKey, keyToSign string) (string, error) {
	if keyToSign == "" {
		keyToSign = "key1"
	}

	for _, k := range keys {
		if strings.EqualFold(k.KeyName, keyToSign) {
			return k.Value, nil
		}
	}

	return "", cerrors.NewReason(cerrors.InvalidArgument, "InvalidValuesForRequestParameters",
		"Values for request parameters are invalid: keyToSign.")
}
