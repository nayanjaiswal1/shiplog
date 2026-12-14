// Package auth issues and checks browser sessions: a short-lived HS256 access
// JWT plus a rotating refresh token whose family is revoked on reuse, and a
// signed double-submit CSRF token. Copied from MindForge's internal/auth and
// made table-agnostic so both products can share it.
package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Claims is the access-token payload. FamilyID ties the token to its refresh
// family, so revoking the family (logout) kills the access token at once.
type Claims struct {
	UserID   string `json:"uid"`
	FamilyID string `json:"sid"`
	jwt.RegisteredClaims
}

func (s *Sessions) createAccessToken(userID, familyID string) (string, error) {
	jti, err := RandomHex(16)
	if err != nil {
		return "", err
	}
	now := time.Now()
	claims := Claims{UserID: userID, FamilyID: familyID, RegisteredClaims: jwt.RegisteredClaims{
		ID:        jti,
		IssuedAt:  jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(now.Add(s.cfg.AccessTTL)),
	}}
	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(s.cfg.JWTSecret))
	if err != nil {
		return "", fmt.Errorf("auth: sign access token: %w", err)
	}
	return signed, nil
}

// parseAccessToken validates signature (HS256 only) and expiry. During a key
// rotation tokens signed with JWTSecretPrevious stay valid until they expire.
func (s *Sessions) parseAccessToken(tokenStr string) (*Claims, error) {
	claims, err := parseWithSecret(s.cfg.JWTSecret, tokenStr)
	if err != nil && s.cfg.JWTSecretPrevious != "" && errors.Is(err, jwt.ErrTokenSignatureInvalid) {
		claims, err = parseWithSecret(s.cfg.JWTSecretPrevious, tokenStr)
	}
	if err != nil {
		return nil, fmt.Errorf("auth: parse token: %w", err)
	}
	if claims.UserID == "" || claims.FamilyID == "" {
		return nil, errors.New("auth: token missing subject")
	}
	return claims, nil
}

func parseWithSecret(secret, tokenStr string) (*Claims, error) {
	claims := &Claims{}
	_, err := jwt.ParseWithClaims(tokenStr, claims, func(*jwt.Token) (any, error) {
		return []byte(secret), nil
	}, jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired())
	return claims, err
}

// HashToken is the hex SHA-256 of a raw token; only hashes are stored.
func HashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// RandomHex returns n random bytes, hex encoded.
func RandomHex(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("auth: random: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// refreshSuccessorDomain separates the successor MAC from the CSRF MAC, which
// is keyed by the same CookieSecret.
const refreshSuccessorDomain = "refresh-successor:"

// successorRefreshToken derives the token that replaces parent on rotation as
// HMAC(CookieSecret, parent). Deterministic so a replay of parent inside the
// reuse grace window (parallel navigations, a lost response) re-emits the very
// successor already issued instead of tripping theft detection.
func (s *Sessions) successorRefreshToken(parent string) (raw, hash string) {
	mac := hmac.New(sha256.New, []byte(s.cfg.CookieSecret))
	mac.Write([]byte(refreshSuccessorDomain + parent))
	raw = hex.EncodeToString(mac.Sum(nil))
	return raw, HashToken(raw)
}

// CreateCSRFToken returns "<random>.<hmac>". The signature lets the server
// reject a csrf_token cookie injected from a sibling subdomain, closing the
// unsigned double-submit weakness.
func (s *Sessions) CreateCSRFToken() (string, error) {
	rnd, err := RandomHex(32)
	if err != nil {
		return "", err
	}
	return rnd + "." + s.csrfSignature(rnd), nil
}

// ValidCSRFToken checks the signature in constant time.
func (s *Sessions) ValidCSRFToken(token string) bool {
	rnd, sig, ok := strings.Cut(token, ".")
	if !ok || rnd == "" || sig == "" {
		return false
	}
	return hmac.Equal([]byte(sig), []byte(s.csrfSignature(rnd)))
}

func (s *Sessions) csrfSignature(rnd string) string {
	mac := hmac.New(sha256.New, []byte(s.cfg.CookieSecret))
	mac.Write([]byte(rnd))
	return hex.EncodeToString(mac.Sum(nil))
}
