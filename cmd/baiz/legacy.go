package main

import (
	"baiz/internal/storage"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
)

func importLegacy(args []string) error {
	flags := flag.NewFlagSet("import-legacy", flag.ContinueOnError)
	source := flags.String("source", "", "legacy SQLite file (read-only)")
	dest := flags.String("data-dir", "", "Baiz destination data directory")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *source == "" || *dest == "" {
		return fmt.Errorf("import-legacy requires -source and -data-dir")
	}
	a, err := filepath.Abs(*source)
	if err != nil {
		return err
	}
	b, err := filepath.Abs(filepath.Join(*dest, "agent.sqlite"))
	if err != nil {
		return err
	}
	if a == b {
		return fmt.Errorf("source and destination must differ")
	}
	db, err := storage.Open(b)
	if err != nil {
		return err
	}
	defer db.Close()
	report, err := db.ImportLegacy(context.Background(), a)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(report)
}
