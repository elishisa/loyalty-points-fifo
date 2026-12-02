package main

import (
	"log"
	"net/http"
	"os"
	"time"

	"github.com/elishisa/loyalty-points-fifo/api"
	"github.com/elishisa/loyalty-points-fifo/points"
)

func main() {
	addr := ":8080"
	if p := os.Getenv("PORT"); p != "" {
		addr = ":" + p
	}

	srv := &api.Server{Ledger: points.NewLedger(points.DefaultConfig), Now: time.Now}

	log.Printf("loyalty-points-fifo listening on %s", addr)
	log.Fatal(http.ListenAndServe(addr, srv.Routes()))
}
