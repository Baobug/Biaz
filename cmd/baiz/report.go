package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"baiz/internal/platform"
)

func exportReport(args []string) error {
	flags := flag.NewFlagSet("report", flag.ContinueOnError)
	root := flags.String("data-dir", env("BAIZ_DATA_DIR", ""), "running host data directory (read-only snapshot)")
	task := flags.String("task", "", "completed task ID")
	replay := flags.String("reuse-session", "", "reprint a completed report-writer session without another model call")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *root == "" || *task == "" {
		return fmt.Errorf("report requires -data-dir and -task")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	var result platform.ReportSnapshotExport
	var err error
	if *replay != "" {
		result, err = platform.ReprintTaskReportSnapshot(ctx, *root, *task, *replay)
	} else {
		result, err = platform.ExportTaskReportSnapshot(ctx, *root, *task)
	}
	if result.TaskID != "" {
		if e := json.NewEncoder(os.Stdout).Encode(result); e != nil {
			return e
		}
	}
	return err
}
