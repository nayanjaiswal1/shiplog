package runnerapi

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"time"
)

// Purposes keep a value made for one use from being accepted for another.
const (
	purposeTicket = "ticket"
	purposeCookie = "cookie"
)

// ErrBadTicket is returned for any invalid, expired or foreign ticket or cookie.
var ErrBadTicket = errors.New("runnerapi: bad ticket")

// Sign returns "<expiry unix>.<base64url HMAC-SHA256(key, purpose|host|expiry)>".
func sign(key []byte, purpose, host string, exp time.Time) string {
	e := strconv.FormatInt(exp.Unix(), 10)
	m := hmac.New(sha256.New, key)
	m.Write([]byte(purpose + "|" + host + "|" + e))
	return e + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func verify(key []byte, purpose, host, v string, now time.Time) error {
	e, _, ok := strings.Cut(v, ".")
	if !ok {
		return ErrBadTicket
	}
	n, err := strconv.ParseInt(e, 10, 64)
	if err != nil || now.Unix() >= n {
		return ErrBadTicket
	}
	if !hmac.Equal([]byte(sign(key, purpose, host, time.Unix(n, 0))), []byte(v)) {
		return ErrBadTicket
	}
	return nil
}

// NewTicket is minted by the API for a signed-in member who may see the task;
// it opens the preview at host for TicketTTL.
func NewTicket(key []byte, host string, now time.Time) string {
	return sign(key, purposeTicket, host, now.Add(TicketTTL))
}

// CheckTicket is called by the proxy on TicketPath.
func CheckTicket(key []byte, host, t string, now time.Time) error {
	return verify(key, purposeTicket, host, t, now)
}

// NewCookie is set by the proxy after a good ticket; it lasts CookieTTL.
func NewCookie(key []byte, host string, now time.Time) string {
	return sign(key, purposeCookie, host, now.Add(CookieTTL))
}

// CheckCookie is called by the proxy on every preview request.
func CheckCookie(key []byte, host, c string, now time.Time) error {
	return verify(key, purposeCookie, host, c, now)
}

// Derive returns a stable per-task value for name (hex, 64 characters), used
// for ${random.<name>} and the code-download secret.
func Derive(key []byte, name string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("derive|" + name))
	const hexdigits = "0123456789abcdef"
	sum := m.Sum(nil)
	out := make([]byte, 0, 64)
	for _, b := range sum {
		out = append(out, hexdigits[b>>4], hexdigits[b&15])
	}
	return string(out)
}
