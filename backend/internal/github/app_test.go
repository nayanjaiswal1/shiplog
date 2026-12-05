package github

import "testing"

func TestValidWebhook(t *testing.T) {
	body := []byte(`{"action":"deleted"}`)
	// printf '%s' '{"action":"deleted"}' | openssl dgst -sha256 -hmac s3cret
	good := "sha256=c6039202bd8cea36ae41030e114f6ff7cce517a2c45f94193fccc77d21893c0a"
	for _, c := range []struct {
		secret, header string
		want           bool
	}{
		{"s3cret", good, true},
		{"other", good, false},
		{"s3cret", "sha1=c6039202", false},
		{"s3cret", "sha256=zz", false},
		{"", good, false},
	} {
		if got := ValidWebhook(c.secret, body, c.header); got != c.want {
			t.Errorf("ValidWebhook(%q, %q) = %v", c.secret, c.header, got)
		}
	}
	if ValidWebhook("s3cret", []byte(`{"action":"created"}`), good) {
		t.Error("signature accepted for a different body")
	}
}
