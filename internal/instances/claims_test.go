package instances

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func setupClaimRepo(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	runGit(t, "init", "-q", dir)
	runGit(t, "-C", dir, "config", "user.email", "test@example.com")
	runGit(t, "-C", dir, "config", "user.name", "Test")
	for _, p := range []string{"src/harness.txt", "projects/073/context.md", "projects/074/context.md"} {
		full := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(p+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runGit(t, "-C", dir, "add", ".")
	runGit(t, "-C", dir, "commit", "-qm", "init")
	head := strings.TrimSpace(runGit(t, "-C", dir, "rev-parse", "HEAD"))
	return dir, head
}

func runGit(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func testClaim(instance, zone string) Claim {
	return Claim{
		ContractVersion: ContractVersion,
		Instance:        instance,
		Project:         "p",
		Zones:           Zones{Write: []string{zone}, Read: []string{"src"}},
		Exclusive:       true,
		Status:          ClaimActive,
	}
}

func TestClaimCreateReadAndAnchors(t *testing.T) {
	root, head := setupClaimRepo(t)
	store := NewClaimStore(root)
	c := testClaim("p--i001", "projects/073")
	c.BaseCommit = head
	if err := store.Create(c); err != nil {
		t.Fatal(err)
	}
	got, ok, err := store.Get("p--i001")
	if err != nil || !ok {
		t.Fatalf("get: ok=%v err=%v", ok, err)
	}
	if got.Zones.Write[0] != "projects/073" || got.Status != ClaimActive || !got.Exclusive {
		t.Fatalf("claim = %+v", got)
	}
	if err := ValidateAnchors(root, "HEAD", []string{"projects/073", "src"}); err != nil {
		t.Fatalf("anchors: %v", err)
	}
	if err := ValidateAnchors(root, "HEAD", []string{"projects/999"}); err == nil {
		t.Fatal("missing anchor must fail")
	}
}

func TestClaimVisibleAcrossWorktrees(t *testing.T) {
	root, _ := setupClaimRepo(t)
	wt := filepath.Join(filepath.Dir(root), "wt")
	runGit(t, "-C", root, "worktree", "add", "-q", wt, "-b", "wt-test")
	if err := NewClaimStore(root).Create(testClaim("p--i001", "projects/073")); err != nil {
		t.Fatal(err)
	}
	if c, ok, err := NewClaimStore(wt).Get("p--i001"); err != nil || !ok {
		t.Fatalf("claim must be visible from worktree: ok=%v err=%v", ok, err)
	} else if c.Zones.Write[0] != "projects/073" {
		t.Fatalf("claim = %+v", c)
	}
}

func TestValidateNoTrackedControlPaths(t *testing.T) {
	root, _ := setupClaimRepo(t)
	if err := ValidateNoTrackedControlPaths(root, "HEAD"); err != nil {
		t.Fatalf("clean repo: %v", err)
	}
	p := filepath.Join(root, "vault", ".index", "x.bin")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, "-C", root, "add", "-f", "vault/.index/x.bin")
	runGit(t, "-C", root, "commit", "-qm", "tracked control path")
	if err := ValidateNoTrackedControlPaths(root, "HEAD"); err == nil || !strings.Contains(err.Error(), "tracked control path") {
		t.Fatalf("want tracked-control error, got %v", err)
	}
}

func TestClaimOverlapRejects(t *testing.T) {
	root, _ := setupClaimRepo(t)
	store := NewClaimStore(root)
	if err := store.Create(testClaim("p--i001", "projects/073")); err != nil {
		t.Fatal(err)
	}
	if err := store.Create(testClaim("p--i002", "projects/073")); err == nil || !strings.Contains(err.Error(), "collision") {
		t.Fatalf("same zone: %v", err)
	}
	if err := store.Create(testClaim("p--i003", "projects/073/slides")); err == nil || !strings.Contains(err.Error(), "collision") {
		t.Fatalf("nested zone: %v", err)
	}
	if err := store.Create(testClaim("p--i004", "projects/074")); err != nil {
		t.Fatalf("independent zone: %v", err)
	}
	// Обновление того же экземпляра не конфликтует само с собой.
	c := testClaim("p--i001", "projects/073")
	c.Task = "updated"
	if err := store.Create(c); err != nil {
		t.Fatalf("self update: %v", err)
	}
}

func TestClaimAdvisoryAllowsOverlap(t *testing.T) {
	root, _ := setupClaimRepo(t)
	store := NewClaimStore(root)
	a := testClaim("p--i001", "projects/073")
	a.Advisory = true
	if err := store.Create(a); err != nil {
		t.Fatal(err)
	}
	b := testClaim("p--i002", "projects/073")
	b.Advisory = true
	b.Zones.Write = nil // open-режим: без зон
	if err := store.Create(b); err != nil {
		t.Fatalf("advisory claims must not collide: %v", err)
	}
	// Exclusive claim поверх advisory-зоны по-прежнему запрещён.
	if err := store.Create(testClaim("p--i003", "projects/073")); err == nil || !strings.Contains(err.Error(), "collision") {
		t.Fatalf("exclusive must still collide with advisory: %v", err)
	}
}

func TestClaimRetireReleasesZone(t *testing.T) {
	root, _ := setupClaimRepo(t)
	store := NewClaimStore(root)
	if err := store.Create(testClaim("p--i001", "projects/073")); err != nil {
		t.Fatal(err)
	}
	if err := store.SetStatus("p--i001", ClaimDeleted); err != nil {
		t.Fatal(err)
	}
	if err := store.Create(testClaim("p--i002", "projects/073")); err != nil {
		t.Fatalf("zone must be free after retire: %v", err)
	}
}

func TestClaimConcurrentOverlap(t *testing.T) {
	root, _ := setupClaimRepo(t)
	store := NewClaimStore(root)
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, id := range []string{"p--i001", "p--i002"} {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			results <- store.Create(testClaim(id, "projects/073"))
		}(id)
	}
	wg.Wait()
	close(results)
	ok, failed := 0, 0
	for err := range results {
		if err == nil {
			ok++
		} else {
			failed++
		}
	}
	if ok != 1 || failed != 1 {
		t.Fatalf("concurrent claims: ok=%d failed=%d", ok, failed)
	}
}

func TestZoneHelpers(t *testing.T) {
	if !ZoneContains("projects/073", "projects/073/context.md") {
		t.Fatal("contains")
	}
	if ZoneContains("projects/073", "projects/0730/x") {
		t.Fatal("prefix must respect path segments")
	}
	if !ZonesOverlap("projects/073", "projects/073/slides") {
		t.Fatal("nested overlap")
	}
	if ZonesOverlap("projects/073", "projects/074") {
		t.Fatal("independent must not overlap")
	}
	if _, err := NormalizeZone("projects/*"); err == nil {
		t.Fatal("globs must be rejected")
	}
	if err := ValidatePath(testClaim("p--i001", "projects/073"), "projects/073/x"); err != nil {
		t.Fatal(err)
	}
	c := testClaim("p--i001", "projects/073")
	c.Zones.Local = []string{"inbox", "tickets", "memory"}
	if err := ValidatePath(c, "inbox/x.md"); err != nil {
		t.Fatalf("local path must be allowed: %v", err)
	}
	if err := ValidatePath(testClaim("p--i001", "projects/073"), "src/x"); err == nil {
		t.Fatal("outside zone must fail")
	}
}

// writeLegacyClaimRef кладёт claim в старый ref refs/tgtmux/claims —
// фикстура миграции.
func writeLegacyClaimRef(t *testing.T, root string, c Claim) {
	t.Helper()
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	blob, err := gitInput(root, append(data, '\n'), "hash-object", "-w", "--stdin")
	if err != nil {
		t.Fatal(err)
	}
	idx, err := os.CreateTemp("", "legacy-claims-index-*")
	if err != nil {
		t.Fatal(err)
	}
	idxName := idx.Name()
	idx.Close()
	defer os.Remove(idxName)
	env := []string{"GIT_INDEX_FILE=" + idxName}
	if _, err := gitOutputEnv(root, env, "read-tree", "--empty"); err != nil {
		t.Fatal(err)
	}
	p := LegacyClaimsDir + "/" + c.Instance + ".json"
	if _, err := gitOutputEnv(root, env, "update-index", "--add", "--cacheinfo", "100644,"+blob+","+p); err != nil {
		t.Fatal(err)
	}
	tree, err := gitOutputEnv(root, env, "write-tree")
	if err != nil {
		t.Fatal(err)
	}
	commit, err := gitOutputEnv(root, nil,
		"-c", "user.name=test", "-c", "user.email=test@example.com",
		"commit-tree", tree, "-m", "legacy claim")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gitOutputEnv(root, nil, "update-ref", LegacyClaimsRef, commit); err != nil {
		t.Fatal(err)
	}
}

// Legacy-ref виден через ReadAll; первая запись мигрирует все claim’ы в
// новый ref refs/godpack/claims.
func TestLegacyClaimsRefReadAndMigrate(t *testing.T) {
	root, head := setupClaimRepo(t)
	legacy := testClaim("p--i001", "projects/073")
	legacy.BaseCommit = head
	writeLegacyClaimRef(t, root, legacy)

	store := NewClaimStore(root)
	all, err := store.ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := all["p--i001"]; !ok {
		t.Fatal("legacy claim not visible")
	}

	if err := store.Create(testClaim("p--i002", "projects/074")); err != nil {
		t.Fatalf("create after legacy: %v", err)
	}
	ref, legacyRef, err := store.ref()
	if err != nil {
		t.Fatal(err)
	}
	if legacyRef || ref == "" {
		t.Fatalf("new ref not created: ref=%q legacy=%v", ref, legacyRef)
	}
	all, err = store.ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("claims after migration = %d, want 2: %+v", len(all), all)
	}
	if _, err := gitOutputEnv(root, nil, "rev-parse", "--verify", LegacyClaimsRef); err != nil {
		t.Fatalf("legacy ref must be kept: %v", err)
	}
}
