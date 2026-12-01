package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"

	"meldra/internal/task"
)

func inspectPrivateFile(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("expected a private regular file: %s", path)
	}
	return info, nil
}

func OpenInspection(ctx context.Context, dir string) (*Store, error) {
	dir, err := privateRoot(dir)
	if err != nil {
		return nil, err
	}
	if err := rejectSymlinkAncestors(dir); err != nil {
		return nil, err
	}
	root, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !root.IsDir() || root.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("expected a private directory: %s", dir)
	}
	path := filepath.Join(dir, "tasks.db")
	info, err := inspectPrivateFile(path)
	if err != nil {
		return nil, err
	}
	if info.Size() > MaxDatabaseBytes {
		return nil, task.ErrLimit
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := inspectPrivateFile(path + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(5000)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	var schema int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&schema); err != nil {
		db.Close()
		return nil, err
	}
	if schema < 1 || schema > task.DatabaseSchemaVersion {
		db.Close()
		return nil, fmt.Errorf("unsupported task database schema %d", schema)
	}
	return &Store{dir: dir, db: db}, nil
}

type History struct {
	Runs      []task.Run
	Events    []task.Event
	Calls     []task.ToolCall
	Approvals []task.Approval
	Processes []task.Process
}

func (s *Store) InspectHistory(ctx context.Context, taskID, runID string) (History, error) {
	var h History
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return h, err
	}
	defer tx.Rollback()
	args := []any{taskID}
	filter, runFilter, eventFilter := "", "", ""
	if runID != "" {
		args = append(args, runID)
		filter, runFilter, eventFilter = " AND run_id=?", " AND id=?", " AND json_extract(CAST(record AS TEXT),'$.run_id')=?"
	}
	h.Runs, err = queryRecords[task.Run](ctx, tx, "SELECT record FROM runs WHERE task_id=?"+runFilter+" ORDER BY started,id", args...)
	if err != nil {
		return h, err
	}
	h.Events, err = queryRecords[task.Event](ctx, tx, "SELECT record FROM events WHERE task_id=?"+eventFilter+" ORDER BY seq", args...)
	if err != nil {
		return h, err
	}
	h.Calls, err = queryRecords[task.ToolCall](ctx, tx, "SELECT record FROM tool_calls WHERE task_id=?"+filter+" ORDER BY planned,id", args...)
	if err != nil {
		return h, err
	}
	h.Approvals, err = queryRecords[task.Approval](ctx, tx, "SELECT record FROM approvals WHERE task_id=?"+filter+" ORDER BY rowid", args...)
	if err != nil {
		return h, err
	}
	var schema int
	if err = tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&schema); err == nil && schema >= 2 {
		h.Processes, err = queryRecords[task.Process](ctx, tx, "SELECT record FROM processes WHERE task_id=?"+filter+" ORDER BY rowid", args...)
	}
	return h, err
}
