package migrate

import (
	"testing"
	"testing/fstest"
)

func TestParseVersion(t *testing.T) {
	tests := []struct {
		name   string
		want   string
		wantOK bool
	}{
		{name: "0001_v2_schema.up.sql", want: "0001_v2_schema", wantOK: true},
		{name: "0002_add_index.up.sql", want: "0002_add_index", wantOK: true},
		{name: "0001_v2_schema.down.sql", want: "", wantOK: false},
		{name: "0001_v2_schema.sql", want: "", wantOK: false},
		{name: "README.md", want: "", wantOK: false},
		{name: ".up.sql", want: "", wantOK: false},
		{name: "", want: "", wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ParseVersion(tt.name)
			if got != tt.want || ok != tt.wantOK {
				t.Fatalf("ParseVersion(%q) = (%q, %v), want (%q, %v)", tt.name, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestListUpMigrationsOnlyUpSQL(t *testing.T) {
	fsys := fstest.MapFS{
		"0002_second.up.sql":  &fstest.MapFile{Data: []byte("-- second")},
		"0001_first.up.sql":   &fstest.MapFile{Data: []byte("-- first")},
		"0010_tenth.up.sql":   &fstest.MapFile{Data: []byte("-- tenth")},
		"0001_first.down.sql": &fstest.MapFile{Data: []byte("-- down")},
		"notes.txt":           &fstest.MapFile{Data: []byte("not a migration")},
	}

	got, err := ListUpMigrations(fsys)
	if err != nil {
		t.Fatalf("ListUpMigrations() error = %v", err)
	}
	want := []string{"0001_first", "0002_second", "0010_tenth"}
	if len(got) != len(want) {
		t.Fatalf("ListUpMigrations() returned %d migrations, want %d: %+v", len(got), len(want), got)
	}
	for i, version := range want {
		if got[i].Version != version {
			t.Fatalf("migration[%d].Version = %q, want %q", i, got[i].Version, version)
		}
	}
}

func TestSortMigrationsOrdersByVersion(t *testing.T) {
	files := []MigrationFile{
		{Version: "0003_c", Path: "0003_c.up.sql"},
		{Version: "0001_a", Path: "0001_a.up.sql"},
		{Version: "0010_j", Path: "0010_j.up.sql"},
		{Version: "0002_b", Path: "0002_b.up.sql"},
	}
	SortMigrations(files)

	want := []string{"0001_a", "0002_b", "0003_c", "0010_j"}
	for i, version := range want {
		if files[i].Version != version {
			t.Fatalf("sorted[%d].Version = %q, want %q", i, files[i].Version, version)
		}
	}
}

func TestPlanMigrationsSkipsApplied(t *testing.T) {
	fsys := fstest.MapFS{
		"0001_first.up.sql":  &fstest.MapFile{Data: []byte("-- first")},
		"0002_second.up.sql": &fstest.MapFile{Data: []byte("-- second")},
		"0003_third.up.sql":  &fstest.MapFile{Data: []byte("-- third")},
	}

	pending, err := PlanMigrations(fsys, map[string]bool{"0001_first": true, "0003_third": true})
	if err != nil {
		t.Fatalf("PlanMigrations() error = %v", err)
	}
	if len(pending) != 1 || pending[0].Version != "0002_second" {
		t.Fatalf("PlanMigrations() = %+v, want only 0002_second", pending)
	}
}

func TestPlanMigrationsEmpty(t *testing.T) {
	pending, err := PlanMigrations(fstest.MapFS{}, nil)
	if err != nil {
		t.Fatalf("PlanMigrations() error = %v", err)
	}
	if len(pending) != 0 {
		t.Fatalf("PlanMigrations() = %+v, want empty", pending)
	}
}

func TestPlanMigrationsIgnoresDownOnly(t *testing.T) {
	fsys := fstest.MapFS{
		"0001_first.down.sql": &fstest.MapFile{Data: []byte("-- down")},
	}
	pending, err := PlanMigrations(fsys, nil)
	if err != nil {
		t.Fatalf("PlanMigrations() error = %v", err)
	}
	if len(pending) != 0 {
		t.Fatalf("PlanMigrations() = %+v, want empty", pending)
	}
}
