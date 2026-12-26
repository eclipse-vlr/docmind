// Command demo serves a standalone read-only demonstration.
package main

import (
	"log"
	"net/http"
	"time"

	"docmind/internal/httpapi"
)

func main() {
	server := http.Server{Addr: ":8080", Handler: httpapi.NewDemoHandler(), ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 8 * time.Second, WriteTimeout: 12 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10}
	log.Fatal(server.ListenAndServe())
}
