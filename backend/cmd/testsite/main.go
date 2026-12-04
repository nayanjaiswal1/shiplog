// Command testsite serves the browser agent's test shop on loopback.
//
//	go run ./cmd/testsite [addr]   (default 127.0.0.1:3999)
//
// Add the address to SHIPLOG_AGENT_ALLOW_HOSTS so the agent may open it.
package main

import (
	"log"
	"net/http"
	"os"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/testsite"
)

func main() {
	addr := "127.0.0.1:3999"
	if len(os.Args) > 1 {
		addr = os.Args[1]
	}
	log.Printf("testsite on http://%s", addr)
	srv := &http.Server{Addr: addr, Handler: testsite.Handler(), ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(srv.ListenAndServe())
}
