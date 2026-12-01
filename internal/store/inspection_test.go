package store

import (
	"os"
	"path/filepath"
	"testing"

	"meldra/internal/task"
)

func TestInspectionSeesLiveWALWithoutMigratingOrRecovering(t *testing.T) {
	f := setup(t)
	if _, err := f.s.db.Exec("DROP TABLE processes; PRAGMA user_version=1"); err != nil {
		t.Fatal(err)
	}
	c := plan(t, f, "edit_file", task.Write)
	if err := f.s.StartTool(t.Context(), f.l, c.ID); err != nil {
		t.Fatal(err)
	}
	db, err := OpenInspection(t.Context(), f.s.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h, err := db.InspectHistory(t.Context(), f.task.ID, f.run.ID)
	if err != nil || len(h.Runs) != 1 || len(h.Calls) != 1 || h.Runs[0].Status != task.RunRunning || h.Calls[0].Status != task.ToolRunning || len(h.Events) != 3 || len(h.Processes) != 0 {
		t.Fatalf("unexpected live schema-1 view: %+v, %v", h, err)
	}
	if _, err := db.db.Exec("UPDATE tasks SET updated='changed'"); err == nil {
		t.Fatal("inspection handle writable")
	}
	var version int
	if err := f.s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 1 {
		t.Fatalf("inspection migrated store: %d, %v", version, err)
	}
	if _, err := f.s.db.Exec("PRAGMA user_version=3"); err != nil {
		t.Fatal(err)
	}
	if other, err := OpenInspection(t.Context(), f.s.dir); err == nil {
		other.Close()
		t.Fatal("accepted future schema")
	}
}

func TestInspectionRejectsUnsafePathsWithoutRepair(t *testing.T) {
	f := setup(t)
	for _, p := range []string{f.s.dir, filepath.Join(f.s.dir, "tasks.db")} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		mode := info.Mode().Perm() | 0040
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		if other, err := OpenInspection(t.Context(), f.s.dir); err == nil {
			other.Close()
			t.Fatalf("accepted non-private path: %s", p)
		}
		got, err := os.Stat(p)
		if err != nil || got.Mode().Perm() != mode {
			t.Fatalf("inspection changed permissions: %s %v", p, err)
		}
		if err := os.Chmod(p, info.Mode().Perm()); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(f.s.dir, link); err != nil {
		t.Fatal(err)
	}
	if other, err := OpenInspection(t.Context(), link); err == nil {
		other.Close()
		t.Fatal("accepted linked store")
	}
}
