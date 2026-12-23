package github

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/nayanjaiswal1/shiplog/backend/internal/gitprovider"
)

func TestScopedToken(t *testing.T) {
	status, calls := http.StatusCreated, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var in struct {
			Repositories []string          `json:"repositories"`
			Permissions  map[string]string `json:"permissions"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if r.Method != http.MethodPost || r.URL.Path != "/app/installations/9/access_tokens" ||
			!slices.Equal(in.Repositories, []string{"web"}) || len(in.Permissions) != 1 || in.Permissions["contents"] != "write" {
			t.Errorf("request %s %s %+v", r.Method, r.URL.Path, in)
		}
		w.WriteHeader(status)
		if status == http.StatusCreated {
			_, _ = w.Write([]byte(`{"token":"ghs_x","expires_at":"2030-01-01T00:00:00Z"}`))
			return
		}
		_, _ = w.Write([]byte(`{"message":"The permissions requested are not granted to this installation."}`))
	}))
	defer srv.Close()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(srv.URL, 1, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	perms := map[string]string{"contents": "write"}
	for range 2 {
		tok, exp, err := app.ScopedToken(ctx, 9, "acme/web", perms)
		if err != nil || tok != "ghs_x" || exp.Year() != 2030 {
			t.Fatalf("token %q %v %v", tok, exp, err)
		}
	}
	if calls != 2 {
		t.Errorf("%d requests for two tokens: scoped tokens must not be cached", calls)
	}
	for code, want := range map[int]error{
		http.StatusUnprocessableEntity: gitprovider.ErrPermission,
		http.StatusForbidden:           gitprovider.ErrPermission,
		http.StatusNotFound:            gitprovider.ErrNotFound,
	} {
		status = code
		if _, _, err := app.ScopedToken(ctx, 9, "acme/web", perms); !errors.Is(err, want) {
			t.Errorf("status %d: %v, want %v", code, err, want)
		}
	}
	if _, _, err := app.ScopedToken(ctx, 9, "acme/web", nil); err == nil {
		t.Error("token without permissions requested")
	}
}
