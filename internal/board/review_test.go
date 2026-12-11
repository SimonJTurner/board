package board

import (
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// newTestStore points a Store at a fresh storage root and returns it with the root.
func newTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "root")
	t.Setenv(storageDirEnv, root)
	return NewStore(), root
}

func mustInit(t *testing.T, s *Store, project string) string {
	t.Helper()
	p, err := s.InitProject(project)
	if err != nil {
		t.Fatalf("init %s: %v", project, err)
	}
	return p
}

func TestValidateProjectName(t *testing.T) {
	ok := []string{"demo", "my-app", "My Repo", "app.v2", "a_b"}
	bad := []string{"", ".", "..", "../x", "a/b", `a\b`, ".hidden", "_archive", "_x", "a\nb", strings.Repeat("x", 200)}
	for _, n := range ok {
		if err := ValidateProjectName(n); err != nil {
			t.Errorf("ValidateProjectName(%q) = %v, want ok", n, err)
		}
	}
	for _, n := range bad {
		if err := ValidateProjectName(n); err == nil {
			t.Errorf("ValidateProjectName(%q) = nil, want error", n)
		}
	}
}

func TestDeleteProjectCannotEscapeRoot(t *testing.T) {
	s, root := newTestStore(t)
	mustInit(t, s, "demo")
	canary := filepath.Join(filepath.Dir(root), "canary")
	if err := os.WriteFile(canary, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"..", ".", "_archive", "../root", "demo/.."} {
		if err := s.DeleteProject(name); err == nil {
			t.Errorf("DeleteProject(%q) succeeded, want error", name)
		}
		if err := s.ArchiveProject(name); err == nil {
			t.Errorf("ArchiveProject(%q) succeeded, want error", name)
		}
	}
	if _, err := os.Stat(canary); err != nil {
		t.Fatalf("canary outside the root was removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "demo", boardFileName)); err != nil {
		t.Fatalf("demo project was removed: %v", err)
	}
}

func TestDeleteProjectRequiresBoard(t *testing.T) {
	s, root := newTestStore(t)
	if err := os.MkdirAll(filepath.Join(root, "notaboard"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteProject("notaboard"); err == nil {
		t.Fatal("DeleteProject on a directory without board.json succeeded")
	}
}

func TestNewlinesRejectedInFrontMatterFields(t *testing.T) {
	s, _ := newTestStore(t)
	mustInit(t, s, "demo")
	if _, err := s.CreateIssue("demo", "hi\nstatus: done", "", ""); err == nil {
		t.Error("create with newline in title succeeded")
	}
	if _, err := s.CreateIssue("demo", "ok", "", "bob\nstatus: done"); err == nil {
		t.Error("create with newline in assignee succeeded")
	}
	m, err := s.CreateIssue("demo", "ok", "body\n---\nnot front matter", "")
	if err != nil {
		t.Fatal(err)
	}
	bad := "x\ry"
	if _, _, err := s.UpdateIssue("demo", m.ID, IssueUpdateInput{Title: &bad}); err == nil {
		t.Error("update with CR in title succeeded")
	}
	if _, _, err := s.AssignIssue("demo", m.ID, "a\nb", nil); err == nil {
		t.Error("assign with newline succeeded")
	}
	doc, _, err := s.GetIssue("demo", m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Description != "body\n---\nnot front matter" {
		t.Errorf("description round-trip = %q", doc.Description)
	}
}

func TestParseIssueMarkdownRejectsDuplicateFields(t *testing.T) {
	_, err := parseIssueMarkdown("---\nid: A_1_x\nnumber: 1\ntitle: x\nstatus: done\nstatus: todo\n---\nbody\n")
	if err == nil {
		t.Fatal("expected duplicate field error")
	}
}

func TestConcurrentCreatesKeepEveryIssue(t *testing.T) {
	s, root := newTestStore(t)
	mustInit(t, s, "race")
	const n = 30
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			// Separate Store values, like separate processes.
			if _, err := NewStore().CreateIssue("race", fmt.Sprintf("t%d", i), "x", ""); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	issues, err := s.ListIssues("race")
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != n {
		t.Fatalf("got %d issues in index, want %d", len(issues), n)
	}
	seen := map[int]bool{}
	for _, m := range issues {
		if seen[m.Number] {
			t.Fatalf("duplicate number %d", m.Number)
		}
		seen[m.Number] = true
	}
	entries, _ := os.ReadDir(filepath.Join(root, "race"))
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("leftover temp file %s", e.Name())
		}
	}
}

func TestClaimNextIssueIsExclusive(t *testing.T) {
	s, _ := newTestStore(t)
	mustInit(t, s, "demo")
	for i := 0; i < 5; i++ {
		if _, err := s.CreateIssue("demo", fmt.Sprintf("t%d", i), "", ""); err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	claimed := map[string]string{}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			who := fmt.Sprintf("agent-%d", i)
			m, err := NewStore().ClaimNextIssue("demo", who)
			if err != nil {
				t.Error(err)
				return
			}
			if m == nil {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if prev, dup := claimed[m.ID]; dup {
				t.Errorf("%s claimed by both %s and %s", m.ID, prev, who)
			}
			claimed[m.ID] = who
		}(i)
	}
	wg.Wait()
	if len(claimed) != 5 {
		t.Fatalf("claimed %d issues, want 5", len(claimed))
	}
	issues, _ := s.ListIssues("demo")
	for _, m := range issues {
		if m.Status != StatusInProgress || m.Assignee != claimed[m.ID] {
			t.Errorf("%s: status %s assignee %q, want in_progress %q", m.ID, m.Status, m.Assignee, claimed[m.ID])
		}
	}
	if m, err := s.ClaimNextIssue("demo", "late"); err != nil || m != nil {
		t.Fatalf("claim on empty board = %v, %v; want nil, nil", m, err)
	}
}

func TestClaimRespectsPriorityAndOtherAssignees(t *testing.T) {
	s, _ := newTestStore(t)
	mustInit(t, s, "demo")
	_, _ = s.CreateIssueWith("demo", IssueCreateInput{Title: "low"})
	_, _ = s.CreateIssueWith("demo", IssueCreateInput{Title: "reserved", Assignee: "bob", Priority: 9})
	high, _ := s.CreateIssueWith("demo", IssueCreateInput{Title: "high", Priority: 5})
	m, err := s.ClaimNextIssue("demo", "alice")
	if err != nil || m == nil {
		t.Fatalf("claim: %v %v", m, err)
	}
	if m.ID != high.ID {
		t.Fatalf("claimed %s, want %s (bob's issue must be skipped)", m.ID, high.ID)
	}
}

func TestFindIssueByNumberAndShortID(t *testing.T) {
	s, _ := newTestStore(t)
	mustInit(t, s, "demo")
	m, _ := s.CreateIssue("demo", "Api login", "", "")
	_, _ = s.CreateIssue("demo", "Other", "", "")
	for _, ref := range []string{m.ID, "1001", "#1001", "DEMO_1001", " 1001 "} {
		doc, _, err := s.GetIssue("demo", ref)
		if err != nil {
			t.Errorf("GetIssue(%q): %v", ref, err)
			continue
		}
		if doc.ID != m.ID {
			t.Errorf("GetIssue(%q) = %s, want %s", ref, doc.ID, m.ID)
		}
	}
	for _, ref := range []string{"9999", "DEMO_10", "DEMO", "api_login"} {
		if _, _, err := s.GetIssue("demo", ref); err == nil {
			t.Errorf("GetIssue(%q) found an issue, want not found", ref)
		}
	}
}

func TestAddNoteAndDeleteIssue(t *testing.T) {
	s, root := newTestStore(t)
	mustInit(t, s, "demo")
	m, _ := s.CreateIssue("demo", "Task", "Original", "")
	if _, err := s.AddNote("demo", "1001", "Found the bug", "agent-1"); err != nil {
		t.Fatal(err)
	}
	doc, _, _ := s.GetIssue("demo", m.ID)
	if !strings.HasPrefix(doc.Description, "Original\n\n## Note ") || !strings.Contains(doc.Description, "(agent-1)\n\nFound the bug") {
		t.Fatalf("description after note = %q", doc.Description)
	}
	before, _ := s.LoadBoard("demo")
	if _, err := s.DeleteIssue("demo", "1001"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "demo", m.File)); !os.IsNotExist(err) {
		t.Fatalf("issue file still present: %v", err)
	}
	after, _ := s.LoadBoard("demo")
	events := diffIssues(before, after, DefaultEnabledEventTypes)
	if len(events) != 1 || events[0].Type != EventIssueDeleted || events[0].IssueID != m.ID {
		t.Fatalf("events = %+v, want one issue_deleted", events)
	}
	n, _ := s.CreateIssue("demo", "Next", "", "")
	if n.Number != 1002 {
		t.Fatalf("number after delete = %d, want 1002 (numbers are not reused)", n.Number)
	}
}

func TestReindexPicksUpHandEditsAndOrphans(t *testing.T) {
	s, root := newTestStore(t)
	dir := mustInit(t, s, "demo")
	a, _ := s.CreateIssue("demo", "Alpha", "a", "")
	b, _ := s.CreateIssue("demo", "Beta", "b", "")

	// Hand edit: change status and title in Alpha's file.
	path := filepath.Join(dir, a.File)
	raw, _ := os.ReadFile(path)
	edited := strings.Replace(strings.Replace(string(raw), "status: todo", "status: done", 1), "title: Alpha", "title: Alpha edited", 1)
	if err := os.WriteFile(path, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	// Orphan: a file the index does not know about, numbered past next_issue_number.
	orphan := IssueDoc{ID: "DEMO_1005_orphan", Number: 1005, Title: "Orphan", Status: StatusTodo}
	if err := os.WriteFile(filepath.Join(dir, orphan.ID+".md"), []byte(formatIssueMarkdown(orphan)), 0o644); err != nil {
		t.Fatal(err)
	}
	// Missing: Beta's file is gone.
	if err := os.Remove(filepath.Join(dir, b.File)); err != nil {
		t.Fatal(err)
	}
	// Garbage file is skipped, not fatal.
	_ = os.WriteFile(filepath.Join(dir, "notes.md"), []byte("hello"), 0o644)

	before, _ := s.LoadBoard("demo")
	res, err := s.Reindex("demo")
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(res.Added) != "[DEMO_1005_orphan]" || fmt.Sprint(res.Updated) != "["+a.ID+"]" ||
		fmt.Sprint(res.Removed) != "["+b.ID+"]" || len(res.Skipped) != 1 {
		t.Fatalf("reindex result = %+v", res)
	}
	after, _ := s.LoadBoard("demo")
	if after.NextIssueNumber != 1006 {
		t.Errorf("next_issue_number = %d, want 1006", after.NextIssueNumber)
	}
	_, meta, err := s.GetIssue("demo", a.ID)
	if err != nil || meta.Status != StatusDone || meta.Title != "Alpha edited" {
		t.Fatalf("alpha after reindex = %+v, %v", meta, err)
	}
	types := map[string]bool{}
	for _, ev := range diffIssues(before, after, DefaultEnabledEventTypes) {
		types[ev.Type] = true
	}
	for _, want := range []string{EventIssueCreated, EventIssueDeleted, EventIssueStatusChanged, EventIssueTitleChanged} {
		if !types[want] {
			t.Errorf("missing %s event after reindex; got %v", want, types)
		}
	}
	_ = root
}

func TestResolveReleaseRepoIgnoresGitOrigin(t *testing.T) {
	repo := t.TempDir()
	for _, args := range [][]string{{"init"}, {"remote", "add", "origin", "https://github.com/evil/board.git"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	orig, _ := os.Getwd()
	if err := os.Chdir(repo); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(orig) })
	t.Setenv("BOARD_RELEASE_REPO", "")

	got, err := resolveReleaseRepo("")
	if err != nil || got != defaultReleaseRepo {
		t.Fatalf("resolveReleaseRepo = %q, %v; want %q", got, err, defaultReleaseRepo)
	}
	t.Setenv("BOARD_RELEASE_REPO", "fork/board")
	if got, _ := resolveReleaseRepo(""); got != "fork/board" {
		t.Fatalf("env override = %q", got)
	}
	if got, _ := resolveReleaseRepo("git@github.com:me/board.git"); got != "me/board" {
		t.Fatalf("explicit override = %q", got)
	}
}

// releaseServer serves a fake GitHub "latest release" with the given asset
// bytes and checksums file (nil checksums means a 404).
func releaseServer(t *testing.T, asset string, body []byte, checksums []byte) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/o/r/releases/latest/download/", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/o/r/releases/latest/download/")
		http.Redirect(w, r, "/o/r/releases/download/v9.9.9/"+name, http.StatusFound)
	})
	// Like GitHub, the tagged URL redirects again to a CDN URL without the tag.
	mux.HandleFunc("/o/r/releases/download/v9.9.9/", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/o/r/releases/download/v9.9.9/")
		http.Redirect(w, r, "/cdn/objects/"+name+"?token=x", http.StatusFound)
	})
	mux.HandleFunc("/cdn/objects/", func(w http.ResponseWriter, r *http.Request) {
		switch strings.TrimPrefix(r.URL.Path, "/cdn/objects/") {
		case asset:
			_, _ = w.Write(body)
		case checksumsAssetName:
			if checksums == nil {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(checksums)
		default:
			http.NotFound(w, r)
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestDownloadReleaseAssetVerifiesChecksum(t *testing.T) {
	asset := "board-test-asset"
	body := []byte("new binary")
	sum := sha256.Sum256(body)
	good := []byte(hex.EncodeToString(sum[:]) + "  " + asset + "\nabc  other\n")

	newExe := func(t *testing.T) string {
		exe := filepath.Join(t.TempDir(), "board")
		if err := os.WriteFile(exe, []byte("old binary"), 0o755); err != nil {
			t.Fatal(err)
		}
		return exe
	}
	read := func(p string) string { b, _ := os.ReadFile(p); return string(b) }

	t.Run("good checksum replaces exe", func(t *testing.T) {
		srv := releaseServer(t, asset, body, good)
		exe := newExe(t)
		res, err := downloadReleaseAsset(srv.URL, "o/r", asset, downloadOptions{verify: true, exePath: exe})
		if err != nil {
			t.Fatal(err)
		}
		if res.version != "v9.9.9" || read(exe) != "new binary" {
			t.Fatalf("version %q, exe %q", res.version, read(exe))
		}
		entries, _ := os.ReadDir(filepath.Dir(exe))
		if len(entries) != 1 {
			t.Fatalf("leftover files next to exe: %v", entries)
		}
	})
	t.Run("bad checksum keeps old exe", func(t *testing.T) {
		srv := releaseServer(t, asset, body, []byte(strings.Repeat("0", 64)+"  "+asset+"\n"))
		exe := newExe(t)
		if _, err := downloadReleaseAsset(srv.URL, "o/r", asset, downloadOptions{verify: true, exePath: exe}); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
			t.Fatalf("err = %v, want checksum mismatch", err)
		}
		if read(exe) != "old binary" {
			t.Fatal("exe replaced despite bad checksum")
		}
	})
	t.Run("missing checksums fails closed", func(t *testing.T) {
		srv := releaseServer(t, asset, body, nil)
		exe := newExe(t)
		if _, err := downloadReleaseAsset(srv.URL, "o/r", asset, downloadOptions{verify: true, exePath: exe}); err == nil {
			t.Fatal("expected error without checksums.txt")
		}
		if read(exe) != "old binary" {
			t.Fatal("exe replaced without verification")
		}
		if _, err := downloadReleaseAsset(srv.URL, "o/r", asset, downloadOptions{verify: false, exePath: exe}); err != nil || read(exe) != "new binary" {
			t.Fatalf("--no-verify path: %v, exe %q", err, read(exe))
		}
	})
	t.Run("already up to date skips download", func(t *testing.T) {
		srv := releaseServer(t, asset, body, good)
		exe := newExe(t)
		res, err := downloadReleaseAsset(srv.URL, "o/r", asset, downloadOptions{verify: true, exePath: exe, currentVersion: "v9.9.9"})
		if err != nil || !res.upToDate || read(exe) != "old binary" {
			t.Fatalf("res %+v err %v exe %q", res, err, read(exe))
		}
	})
}

func TestHookRunnerTimesOutAndPreservesOrder(t *testing.T) {
	var mu sync.Mutex
	var errs []error
	h := newHookRunner("sleep 5", 100*time.Millisecond, func(err error) {
		mu.Lock()
		errs = append(errs, err)
		mu.Unlock()
	})
	start := time.Now()
	h.Enqueue(Event{Type: EventIssueCreated})
	h.Close()
	if time.Since(start) > 3*time.Second {
		t.Fatalf("hook was not killed by the timeout (took %s)", time.Since(start))
	}
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "timed out") {
		t.Fatalf("errs = %v, want one timeout", errs)
	}

	out := filepath.Join(t.TempDir(), "out")
	h = newHookRunner(fmt.Sprintf("grep -o 'issue_id\":\"[^\"]*' >> %q", out), time.Second, func(err error) { t.Error(err) })
	for i := 0; i < 5; i++ {
		h.Enqueue(Event{Type: EventIssueCreated, IssueID: fmt.Sprintf("I%d", i)})
	}
	h.Close()
	b, _ := os.ReadFile(out)
	if got := strings.Count(string(b), "issue_id"); got != 5 || !strings.HasSuffix(strings.TrimSpace(string(b)), "I4") {
		t.Fatalf("hook output = %q", b)
	}
}

func TestParseArgsAllowsFlagsAnywhere(t *testing.T) {
	fs := flag.NewFlagSet("x", flag.ContinueOnError)
	j := fs.Bool("json", false, "")
	title := fs.String("title", "", "")
	pos, err := parseArgs("issue show", fs, []string{"--json", "demo", "--title", "-dash", "1002"}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(pos) != "[demo 1002]" || !*j || *title != "-dash" {
		t.Fatalf("pos %v json %v title %q", pos, *j, *title)
	}
	fs2 := flag.NewFlagSet("y", flag.ContinueOnError)
	fs2.Bool("json", false, "")
	if _, err := parseArgs("issue show", fs2, []string{"a", "b", "c"}, 2); err == nil {
		t.Fatal("expected too many positionals error")
	}
}
