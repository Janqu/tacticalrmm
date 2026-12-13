package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/Janqu/qdt-rmm-go/internal/database"
	"github.com/Janqu/qdt-rmm-go/internal/httpapi"
	"os"
	"time"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "legacy report operation failed; no automatic retry")
		os.Exit(1)
	}
}
func run() error {
	id := flag.Int64("schedule", 0, "schedule ID for read-only preview")
	preview := flag.String("preview", "", "create a new local PDF file (no database mutation or mail)")
	due := flag.Bool("run-due", false, "explicitly claim and deliver reports due in the current minute; no backfill")
	flag.Parse()
	if (*preview != "" && (*id <= 0 || *due)) || (*preview == "" && *id != 0) {
		return errors.New("invalid mode")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	db, err := database.Open(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		return err
	}
	pool, _ := db.DB()
	defer pool.Close()
	if err := httpapi.LoadSecretKeyring(os.Getenv); err != nil {
		return err
	}
	server := &httpapi.Server{DB: db}
	if *preview != "" {
		result, err := server.PreviewLegacyReport(ctx, *id, time.Now().UTC())
		if err != nil {
			return err
		}
		file, err := os.OpenFile(*preview, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, writeErr := file.Write(result.PDF)
		closeErr := file.Close()
		if writeErr != nil {
			return writeErr
		}
		if closeErr != nil {
			return closeErr
		}
		return json.NewEncoder(os.Stdout).Encode(result)
	}
	result, err := server.RunLegacyReports(ctx, time.Now().UTC(), !*due)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}
