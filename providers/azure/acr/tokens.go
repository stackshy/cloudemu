package acr

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

// How long the tokens live.
// https://azure.github.io/acr/AAD-OAuth.html
const (
	refreshTokenTTL = 3 * time.Hour
	accessTokenTTL  = 75 * time.Minute
)

const (
	refreshTokenUse = "refresh_token"
	accessTokenUse  = "access_token"

	signingKeyBytes = 32
	// signingKeyID is the only entry of the signingKeys store.
	signingKeyID = "tokens"

	tokenHeader = `{"alg":"HS256","typ":"JWT"}` //nolint:gosec // the fixed header of every token, not a credential
)

var _ driver.AzureRegistryTokens = (*Mock)(nil)

// tokenClaims is the payload of a registry token. The SDKs read exp of the
// refresh token to know when to ask for a new one.
type tokenClaims struct {
	driver.AzureTokenHolder
	Use     string `json:"grant_type"`
	Issued  int64  `json:"iat"`
	Expires int64  `json:"exp"`
}

// IssueRefreshToken implements driver.AzureRegistryTokens.
func (m *Mock) IssueRefreshToken(_ context.Context, holder driver.AzureTokenHolder) (string, error) {
	return m.issueToken(holder, refreshTokenUse, refreshTokenTTL)
}

// IssueAccessToken implements driver.AzureRegistryTokens.
func (m *Mock) IssueAccessToken(_ context.Context, holder driver.AzureTokenHolder) (string, error) {
	return m.issueToken(holder, accessTokenUse, accessTokenTTL)
}

// VerifyRefreshToken implements driver.AzureRegistryTokens.
//
//cloudemu:nointercept the auth gate's check before the intercepted call; no Azure operation
func (m *Mock) VerifyRefreshToken(_ context.Context, token string) (driver.AzureTokenHolder, error) {
	return m.verifyToken(token, refreshTokenUse)
}

// VerifyAccessToken implements driver.AzureRegistryTokens.
//
//cloudemu:nointercept the auth gate's check before the intercepted call; no Azure operation
func (m *Mock) VerifyAccessToken(_ context.Context, token string) (driver.AzureTokenHolder, error) {
	return m.verifyToken(token, accessTokenUse)
}

func (m *Mock) issueToken(holder driver.AzureTokenHolder, use string, ttl time.Duration) (string, error) {
	key, err := m.signingKey()
	if err != nil {
		return "", err
	}

	now := m.opts.Clock.Now()

	claims, err := json.Marshal(tokenClaims{AzureTokenHolder: holder, Use: use, Issued: now.Unix(), Expires: now.Add(ttl).Unix()})
	if err != nil {
		return "", err
	}

	enc := base64.RawURLEncoding
	unsigned := enc.EncodeToString([]byte(tokenHeader)) + "." + enc.EncodeToString(claims)

	return unsigned + "." + enc.EncodeToString(tokenSignature(key, unsigned)), nil
}

func (m *Mock) verifyToken(token, use string) (driver.AzureTokenHolder, error) {
	bad := errors.New(errors.PermissionDenied, "the registry did not issue this token")

	key, ok := m.signingKeys.Get(signingKeyID)

	i := strings.LastIndexByte(token, '.')
	if !ok || i < 0 {
		return driver.AzureTokenHolder{}, bad
	}

	enc := base64.RawURLEncoding

	sig, err := enc.DecodeString(token[i+1:])
	if err != nil || !hmac.Equal(sig, tokenSignature(key, token[:i])) {
		return driver.AzureTokenHolder{}, bad
	}

	_, payload, _ := strings.Cut(token[:i], ".")

	raw, err := enc.DecodeString(payload)
	if err != nil {
		return driver.AzureTokenHolder{}, bad
	}

	var claims tokenClaims
	if json.Unmarshal(raw, &claims) != nil || claims.Use != use {
		return driver.AzureTokenHolder{}, bad
	}

	if !m.opts.Clock.Now().Before(time.Unix(claims.Expires, 0)) {
		return driver.AzureTokenHolder{}, errors.New(errors.PermissionDenied, "the token has expired")
	}

	return claims.AzureTokenHolder, nil
}

// signingKey returns the key the tokens are signed with, made on first use. It
// is part of the snapshot, so a token outlives a restart.
func (m *Mock) signingKey() ([]byte, error) {
	if key, ok := m.signingKeys.Get(signingKeyID); ok {
		return key, nil
	}

	key := make([]byte, signingKeyBytes)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}

	// Of two first calls one key is kept.
	m.signingKeys.SetIfAbsent(signingKeyID, key)

	key, _ = m.signingKeys.Get(signingKeyID)

	return key, nil
}

func tokenSignature(key []byte, unsigned string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(unsigned))

	return mac.Sum(nil)
}
