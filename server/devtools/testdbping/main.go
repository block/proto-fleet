// Command testdbping checks the host connection before a local database test.
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/block/proto-fleet/server/internal/infrastructure/db"
)

const (
	readyTimeout   = 15 * time.Second
	attemptTimeout = 3 * time.Second
	retryDelay     = 250 * time.Millisecond
)

func main() {
	if err := ping(); err != nil {
		log.Fatal(err)
	}
}

func ping() error {
	config := db.Config{
		Address:  os.Getenv("DB_ADDRESS"),
		Username: os.Getenv("DB_USERNAME"),
		Password: os.Getenv("DB_PASSWORD"),
		Name:     "postgres", // The test harness creates its databases through this connection.
		SSLMode:  os.Getenv("DB_SSL_MODE"),
	}
	conn, err := db.ConnectToDatabase(&config)
	if err != nil {
		return fmt.Errorf("open test database at %s: %w", config.Address, err)
	}
	defer conn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), readyTimeout)
	defer cancel()
	for {
		attemptCtx, attemptCancel := context.WithTimeout(ctx, attemptTimeout)
		err = conn.PingContext(attemptCtx)
		attemptCancel()
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("cannot log in to the test database at %s: %w", config.Address, err)
		case <-time.After(retryDelay):
		}
	}
}
