package store

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"

	"meldra/internal/task"
)

func BenchmarkToolLifecycle(b *testing.B) {
	benchmarkToolRun(b, 1)
}

func BenchmarkMultipleToolCalls(b *testing.B) {
	benchmarkToolRun(b, 10)
}

func benchmarkToolRun(b *testing.B, count int) {
	f := setupTask(b)
	ctx := b.Context()
	b.ReportAllocs()
	for b.Loop() {
		run, err := f.s.StartRun(ctx, f.l, task.Run{TaskID: f.task.ID, Config: task.Config{Model: "bench", Provider: "test"}})
		if err != nil {
			b.Fatal(err)
		}
		f.run = run
		for range count {
			call := plan(b, f, "read_file", task.Read)
			completeTool(b, f, call.ID)
		}
		if err := f.s.FinishRun(ctx, f.l, run.ID, task.RunSucceeded, "completed"); err != nil {
			b.Fatal(err)
		}
	}
}

func completeTool(b *testing.B, f fixture, id string) {
	b.Helper()
	if err := f.s.StartTool(b.Context(), f.l, id); err != nil {
		b.Fatal(err)
	}
	if err := f.s.FinishTool(b.Context(), f.l, id, task.Result{Status: task.ToolSucceeded, Output: "ok"}); err != nil {
		b.Fatal(err)
	}
}

func BenchmarkEventAppend(b *testing.B) {
	f := setupTask(b)
	ctx := b.Context()
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		err := f.s.AppendEvent(ctx, f.l, task.Event{
			TaskID: f.task.ID,
			Kind:   "benchmark",
			Data:   fmt.Appendf(nil, `{"iteration":%d}`, i),
		})
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkEventPagination(b *testing.B) {
	f := setupTask(b)
	ctx := b.Context()
	for range 1000 {
		if err := f.s.AppendEvent(ctx, f.l, task.Event{TaskID: f.task.ID, Kind: "test"}); err != nil {
			b.Fatal(err)
		}
	}
	if err := f.l.Close(); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		var cursor int64
		count := 0
		for {
			events, err := f.s.Events(ctx, f.task.ID, cursor, 100)
			if err != nil {
				b.Fatal(err)
			}
			if len(events) == 0 {
				break
			}
			count += len(events)
			cursor = events[len(events)-1].Sequence
			if cursor != int64(count) {
				b.Fatalf("sequence %d after %d events", cursor, count)
			}
		}
		if count != 1001 {
			b.Fatalf("expected task.created and 1000 appended events, got %d", count)
		}
	}
}

func BenchmarkTaskList(b *testing.B) {
	s, err := Open(filepath.Join(b.TempDir(), "bench"))
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	workspace := b.TempDir()
	ctx := b.Context()
	for i := range 50 {
		if _, err := s.EnsureTask(ctx, task.Task{ID: NewID(), Goal: fmt.Sprintf("task %d", i), Workspace: workspace}); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		tasks, err := s.ListTasks(ctx, workspace, 50)
		if err != nil || len(tasks) != 50 {
			b.Fatalf("expected 50 tasks, got %d: %v", len(tasks), err)
		}
	}
}

func BenchmarkToolLookup(b *testing.B) {
	f := setup(b)
	ctx := b.Context()
	var ids [100]string
	for i := range ids {
		call := plan(b, f, fmt.Sprintf("tool_%d", i), task.Read)
		completeTool(b, f, call.ID)
		ids[i] = call.ID
	}
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		id := ids[i%len(ids)]
		got, err := f.s.GetToolCall(ctx, id)
		if err != nil || got.ID != id || got.Status != task.ToolSucceeded {
			b.Fatalf("lookup %s: got %+v, %v", id, got, err)
		}
	}
}

func BenchmarkApprovalFlow(b *testing.B) {
	f := setup(b)
	ctx := b.Context()
	b.ReportAllocs()
	for b.Loop() {
		call := plan(b, f, "write_file", task.Write)
		approval, err := f.s.RecordApproval(ctx, f.l, task.Approval{
			TaskID:         f.task.ID,
			RunID:          f.run.ID,
			ToolCallID:     call.ID,
			Operation:      "write",
			ParameterHash:  call.ParameterHash,
			WorkspaceState: json.RawMessage(`{"before":"abc"}`),
		})
		if err != nil {
			b.Fatal(err)
		}
		if err := f.s.DecideApproval(ctx, f.l, approval.ID, task.Approved); err != nil {
			b.Fatal(err)
		}
		completeTool(b, f, call.ID)
	}
}
