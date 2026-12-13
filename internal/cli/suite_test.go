package cli

import "testing"

func TestSnapshotName(t *testing.T) {
	for file, want := range map[string]string{
		"data/queries.txt":          "suite.txt",
		"data/classics-queries.txt": "suite-classics-queries.txt",
		"/tmp/mine":                 "suite-mine.txt",
	} {
		if got := snapshotName(file); got != want {
			t.Errorf("snapshotName(%q) = %q, want %q", file, got, want)
		}
	}
}
