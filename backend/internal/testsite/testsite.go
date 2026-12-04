// Package testsite is a small shop used to test the browser agent: a search
// box backed by a JSON API, result links, buttons, and a sign-in form whose
// password field the agent must hand over to the user.
package testsite

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"strings"
)

//go:embed index.html
var index []byte

type product struct {
	ID    int    `json:"id"`
	Name  string `json:"name"`
	Price int    `json:"price"`
}

var products = []product{
	{1, "Trail running shoes", 4999}, {2, "Canvas shoes", 1999}, {3, "Leather office shoes", 3499},
	{4, "Rain jacket", 2999}, {5, "Wool socks", 499}, {6, "Running shorts", 899},
}

// Handler serves the shop.
func Handler() http.Handler {
	mux := http.NewServeMux()
	page := func(w http.ResponseWriter, title, body string) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<!doctype html><html lang="en"><head><meta charset="utf-8"><title>%s · Testshop</title></head>
<body style="font:16px system-ui;margin:32px"><p><a href="/">Back to Testshop</a></p>%s</body></html>`, html.EscapeString(title), body)
	}
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(index)
	})
	mux.HandleFunc("GET /api/search", func(w http.ResponseWriter, r *http.Request) {
		q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
		out := []product{}
		for _, p := range products {
			if q != "" && strings.Contains(strings.ToLower(p.Name), strings.TrimSuffix(q, "s")) {
				out = append(out, p)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("GET /product/{id}", func(w http.ResponseWriter, r *http.Request) {
		for _, p := range products {
			if fmt.Sprint(p.ID) == r.PathValue("id") {
				page(w, p.Name, fmt.Sprintf(`<h1>%s</h1><p>Price: ₹%d</p><button type="button">Add to cart</button>`, html.EscapeString(p.Name), p.Price))
				return
			}
		}
		http.NotFound(w, r)
	})
	mux.HandleFunc("GET /deals", func(w http.ResponseWriter, _ *http.Request) {
		page(w, "Deals", `<h1>Deals</h1><p>No deals today.</p>`)
	})
	mux.HandleFunc("GET /login", func(w http.ResponseWriter, _ *http.Request) {
		page(w, "Sign in", `<h1>Sign in</h1><form><label>Email <input type="email" name="email"></label>
<label>Password <input type="password" name="password"></label><button type="submit">Sign in</button></form>`)
	})
	return mux
}
