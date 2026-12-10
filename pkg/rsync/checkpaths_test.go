package rsync

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestServeCheckPaths(t *testing.T) {
	tests := []struct {
		name string
		path string
		ok   bool
	}{
		{
			name: "two components",
			path: "site/release",
			ok:   true,
		},
		{
			name: "two components and a slash",
			path: "site/release/",
			ok:   true,
		},
		{
			name: "one component",
			path: "site",
		},
		{
			name: "three components",
			path: "site/release/extra",
		},
		{
			name: "the root",
			path: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newRsyncEnv(t)
			e.env = []string{"RSYNC_TEST_CHECK_PATHS=two"}
			writeFile(t, filepath.Join(e.local, "a.txt"), []byte("hello"))

			out, err := e.run("-r", e.local+"/", "host:"+tt.path)
			if tt.ok {
				if err != nil {
					t.Fatalf("rsync to %q failed: %v\n%s", tt.path, err, out)
				}
				return
			}
			if err == nil {
				t.Fatalf("rsync to %q was served\n%s", tt.path, out)
			}
			if !strings.Contains(out, "want 2") && !strings.Contains(out, "one path") {
				t.Errorf("the client was not told why\n%s", out)
			}
		})
	}
}

func TestRemainingPaths(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want int
	}{
		{
			name: "nothing",
		},
		{
			name: "the placeholder alone",
			args: []string{"."},
		},
		{
			name: "one path",
			args: []string{".", "site/release"},
			want: 1,
		},
		{
			name: "several paths",
			args: []string{".", "a/b", "c/d"},
			want: 2,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := remainingPaths(tt.args); len(got) != tt.want {
				t.Errorf("remainingPaths(%q) = %q, want %d", tt.args, got, tt.want)
			}
		})
	}
}
