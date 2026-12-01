package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/instances"
)

func sparseTestRepo(t *testing.T) string {
	t.Helper()
	repo := filepath.Join(t.TempDir(), "repo")
	runGitTest(t, "init", "-q", repo)
	runGitTest(t, "-C", repo, "config", "user.email", "test@example.com")
	runGitTest(t, "-C", repo, "config", "user.name", "Test")
	files := map[string]int{
		"src/small.txt":             4,
		"video_maps/frame.bin":      8,
		"node_modules/pkg/index.js": 8,
		"projects/073/video/out/o":  8,
		"big.bin":                   2 << 20, // 2 MB > 1 MB test threshold
		"weird[1].bin":              2 << 20,
	}
	for p, size := range files {
		full := filepath.Join(repo, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runGitTest(t, "-C", repo, "add", ".")
	runGitTest(t, "-C", repo, "commit", "-qm", "init")
	return repo
}

func TestLightSparsePatterns(t *testing.T) {
	repo := sparseTestRepo(t)
	patterns := lightSparsePatterns(repo, "HEAD",
		instances.Zones{Read: []string{"video_maps"}},
		&InstanceConfig{HeavyMaxMB: 1})
	joined := strings.Join(patterns, "\n")
	for _, want := range []string{
		"/*",
		"!**/video_maps/",
		"!**/node_modules/",
		"!/projects/*/video/out/",
		"!/big.bin",
		`!/weird\[1\].bin`,
		"/video_maps",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("patterns missing %q:\n%s", want, joined)
		}
	}
	if iExcl, iRead := strings.Index(joined, "!/big.bin"), strings.LastIndex(joined, "/video_maps"); iExcl < 0 || iRead < iExcl {
		t.Fatalf("read path must come after excludes:\n%s", joined)
	}
}

func TestOpenSparseWorktreeAndFullFlag(t *testing.T) {
	isolateHome(t)
	repo := sparseTestRepo(t)

	oldTopic, oldStart, oldAlive, oldScaffold, oldSend := instanceCreateTopic, instanceStartTmux, instanceTmuxAlive, instanceScaffold, instanceSendText
	t.Cleanup(func() {
		instanceCreateTopic, instanceStartTmux, instanceTmuxAlive, instanceScaffold, instanceSendText = oldTopic, oldStart, oldAlive, oldScaffold, oldSend
	})
	topic := int64(900)
	instanceCreateTopic = func(_ *Config, _ string) (int64, error) { topic++; return topic, nil }
	instanceStartTmux = func(_, _, _ string, _ bool) error { return nil }
	instanceTmuxAlive = func(string) bool { return true }
	instanceScaffold = func(string) {}
	instanceSendText = func(string, string) error { return nil }

	cfg := &Config{
		GroupID:  1,
		Instance: InstanceConfig{HeavyMaxMB: 1},
		Sessions: map[string]*SessionInfo{"repo": {Path: repo, TopicID: 1}},
	}
	ctx := &ActionContext{Config: cfg, Session: "repo", IO: &fakeActionIO{}}
	if _, err := instanceNewWithZones(ctx, "HEAD", "test", "sparse", "", instances.Zones{}); err != nil {
		t.Fatal(err)
	}
	root, _ := gitOutput(repo, "rev-parse", "--show-toplevel")
	dir := filepath.Dir(root)
	if _, err := os.Stat(filepath.Join(dir, "instances", "repo--i001", "src/small.txt")); err != nil {
		t.Fatalf("small file must be checked out: %v", err)
	}
	for _, p := range []string{"video_maps/frame.bin", "big.bin", "node_modules/pkg/index.js"} {
		if _, err := os.Stat(filepath.Join(dir, "instances", "repo--i001", p)); !os.IsNotExist(err) {
			t.Fatalf("heavy path %s must be excluded (err=%v)", p, err)
		}
	}

	if _, err := instanceNewWithZones(ctx, "HEAD", "test", "full", "", instances.Zones{Full: true}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"video_maps/frame.bin", "big.bin"} {
		if _, err := os.Stat(filepath.Join(dir, "instances", "repo--i002", p)); err != nil {
			t.Fatalf("--full must check out %s: %v", p, err)
		}
	}
}
