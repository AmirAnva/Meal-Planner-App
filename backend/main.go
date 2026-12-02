package main

import (
	"flag"
	"log"
	"net/http"
	"strconv"
	"time"
)

func main() {
	port := flag.Int("port", 8080, "HTTP server port")
	database := flag.String("database", "data/recipes.db", "SQLite database file path")
	tlsCert := flag.String("tls-cert", "", "TLS server certificate path")
	tlsKey := flag.String("tls-key", "", "TLS server private key path")
	flag.Parse()
	if (*tlsCert == "") != (*tlsKey == "") {
		log.Fatal("set both -tls-cert and -tls-key to enable HTTPS")
	}
	store, err := OpenSQLiteRepository(*database)
	if err != nil {
		log.Fatalf("open database: %v", err)
	}
	defer store.Close()

	addr := ":" + strconv.Itoa(*port)
	log.Printf("API listening on %s", addr)
	server := &http.Server{
		Addr: addr, Handler: NewAPI(store),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      65 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	if *tlsCert != "" {
		log.Fatal(server.ListenAndServeTLS(*tlsCert, *tlsKey))
	}
	log.Fatal(server.ListenAndServe())
}
