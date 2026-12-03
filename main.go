// Command turbo-cache-server is a Turborepo remote cache server backed by S3.
//
// Environment:
//
//	CACHE_BUCKET  S3 bucket (required)
//	CACHE_PREFIX  optional object key prefix
//	TURBO_TOKEN   bearer token clients must send (required)
//	LISTEN_ADDR   listen address (default 127.0.0.1:8080)
//
// AWS credentials and region come from the default AWS credential chain.
package main

import (
	"context"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func main() {
	bucket := os.Getenv("CACHE_BUCKET")
	token := os.Getenv("TURBO_TOKEN")
	if bucket == "" || token == "" {
		log.Fatal("CACHE_BUCKET and TURBO_TOKEN are required")
	}
	addr := os.Getenv("LISTEN_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8080"
	}

	cfg, err := config.LoadDefaultConfig(context.Background())
	if err != nil {
		log.Fatalf("aws config: %v", err)
	}
	srv := &Server{
		store:  &S3Store{client: s3.NewFromConfig(cfg), bucket: bucket},
		token:  token,
		prefix: strings.Trim(os.Getenv("CACHE_PREFIX"), "/"),
	}
	hs := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatalf("listen: %v", err)
	}
	// The action waits for this line; print it only after Listen succeeds.
	log.Printf("listening on %s, bucket %s", ln.Addr(), bucket)
	log.Fatal(hs.Serve(ln))
}
