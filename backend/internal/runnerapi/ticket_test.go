package runnerapi

import (
	"testing"
	"time"
)

func TestTicketsAndCookies(t *testing.T) {
	key, other := []byte("0123456789abcdef0123456789abcdef"), []byte("fedcba9876543210fedcba9876543210")
	now := time.Unix(1_800_000_000, 0)
	tk := NewTicket(key, "12-app-x", now)
	if err := CheckTicket(key, "12-app-x", tk, now.Add(30*time.Second)); err != nil {
		t.Fatalf("good ticket refused: %v", err)
	}
	for name, err := range map[string]error{
		"expired":      CheckTicket(key, "12-app-x", tk, now.Add(TicketTTL)),
		"other host":   CheckTicket(key, "13-app-x", tk, now),
		"other key":    CheckTicket(other, "12-app-x", tk, now),
		"as cookie":    CheckCookie(key, "12-app-x", tk, now),
		"tampered exp": CheckTicket(key, "12-app-x", "9999999999"+tk[10:], now),
		"garbage":      CheckTicket(key, "12-app-x", "x", now),
	} {
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	c := NewCookie(key, "12-app-x", now)
	if err := CheckCookie(key, "12-app-x", c, now.Add(CookieTTL-time.Second)); err != nil {
		t.Fatalf("good cookie refused: %v", err)
	}
	if CheckCookie(key, "12-app-x", c, now.Add(CookieTTL)) == nil {
		t.Error("expired cookie accepted")
	}
	if Derive(key, "jwt") == Derive(key, "cookie") || Derive(key, "jwt") != Derive(key, "jwt") || len(Derive(key, "a")) != 64 {
		t.Error("Derive not stable or not distinct")
	}
}
