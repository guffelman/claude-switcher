package sessions

import (
	"archive/tar"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const fixtureID = "0b9a1c2d-0000-4000-8000-000000000001"

func fixtureStore(t *testing.T) string {
	t.Helper()
	dst := t.TempDir()
	if err := copyTree(filepath.Join("testdata", "store"), dst, nil); err != nil {
		t.Fatal(err)
	}
	return dst
}

func TestScanStore(t *testing.T) {
	dir := fixtureStore(t)
	list, err := ScanStore(Store{Dir: dir, Accounts: []string{"work"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("got %d sessions, want 1 (subagent transcripts are not sessions)", len(list))
	}
	s := list[0]
	if s.ID != fixtureID || s.Title != "Uploader retry" || s.Cwd != "/Users/me/proj" {
		t.Errorf("got id=%s title=%q cwd=%q", s.ID, s.Title, s.Cwd)
	}
	if s.Branch != "feat/retry" {
		t.Errorf("branch = %q, want the latest one", s.Branch)
	}
	if s.FirstPrompt != "Add a retry to the uploader" || s.LastPrompt != "thanks, commit it" {
		t.Errorf("prompts = %q / %q", s.FirstPrompt, s.LastPrompt)
	}
	if s.Entrypoint != "cli" || s.Automated {
		t.Errorf("entrypoint=%q automated=%v", s.Entrypoint, s.Automated)
	}
	if s.Prompts != 2 || s.Subagents != 1 {
		t.Errorf("prompts=%d subagents=%d", s.Prompts, s.Subagents)
	}
	if !s.Started.Equal(time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)) || !s.Ended.Equal(time.Date(2026, 11, 20, 10, 6, 0, 0, time.UTC)) {
		t.Errorf("started=%v ended=%v", s.Started, s.Ended)
	}
	if !s.LastPromptAt.Equal(time.Date(2026, 11, 20, 10, 6, 0, 0, time.UTC)) || !s.LastReplyAt.Equal(time.Date(2026, 11, 20, 10, 5, 0, 0, time.UTC)) {
		t.Errorf("last prompt %v, last reply %v", s.LastPromptAt, s.LastReplyAt)
	}
	if s.Owner != "aaaaaaaa-0000-4000-8000-000000000001" {
		t.Errorf("owner = %q, want the session-owner account", s.Owner)
	}
	if s.Size == 0 || s.Project != "-Users-me-proj" {
		t.Errorf("size=%d project=%q", s.Size, s.Project)
	}
}

func TestDigestKeepsConversationAndDropsNoise(t *testing.T) {
	dir := fixtureStore(t)
	turns, err := ReadTurns(filepath.Join(dir, "-Users-me-proj", fixtureID+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	text := Condense(turns, 100000)
	for _, want := range []string{"User: Add a retry to the uploader", "Claude: I'll look at upload.go first.", "[Read /Users/me/proj/upload.go]", "Added retry with backoff", "User: thanks, commit it"} {
		if !strings.Contains(text, want) {
			t.Errorf("digest missing %q:\n%s", want, text)
		}
	}
	for _, unwanted := range []string{"secret plan", "package upload", "local-command-caveat", "<command-name>"} {
		if strings.Contains(text, unwanted) {
			t.Errorf("digest should not contain %q:\n%s", unwanted, text)
		}
	}
}

func TestCondenseFitsBudgetAndKeepsEveryTurn(t *testing.T) {
	var turns []Turn
	for range 50 {
		turns = append(turns, Turn{Role: "user", Text: "question " + strings.Repeat("q", 50)})
		turns = append(turns, Turn{Role: "assistant", Text: "answer " + strings.Repeat("a", 5000)})
	}
	text := Condense(turns, 20000)
	if len(text) > 20000 {
		t.Fatalf("len %d over budget", len(text))
	}
	if n := strings.Count(text, "User: question"); n != 50 {
		t.Errorf("kept %d of 50 user turns", n)
	}
	if n := strings.Count(text, "Claude: answer"); n != 50 {
		t.Errorf("kept %d of 50 assistant turns", n)
	}
}

func TestProjectDirName(t *testing.T) {
	cases := map[string]string{
		"/Users/me/proj":                       "-Users-me-proj",
		"/Users/me/a.b/.claude/worktrees/x_y":  "-Users-me-a-b--claude-worktrees-x-y",
		"/home/me/Projects/Personal/Tools/cli": "-home-me-Projects-Personal-Tools-cli",
	}
	for in, want := range cases {
		if got := ProjectDirName(in); got != want {
			t.Errorf("ProjectDirName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMoveRefilesTranscriptAndSidecar(t *testing.T) {
	dir := fixtureStore(t)
	s := mustOne(t, dir)
	other := absPath("/Users/me/other")
	moved, err := Move(s, other)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, ProjectDirName(other), fixtureID+".jsonl")); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(dir, ProjectDirName(other), fixtureID, "subagents", "agent-1.jsonl")); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(s.Path); !os.IsNotExist(err) {
		t.Errorf("old transcript still there: %v", err)
	}
	if moved.Project != ProjectDirName(other) || moved.Path != filepath.Join(dir, ProjectDirName(other), fixtureID+".jsonl") {
		t.Errorf("moved = %+v", moved)
	}
	if again := mustOne(t, dir); again.Cwd != other {
		t.Errorf("recorded cwd after move = %q; resume would cd to the old dir", again.Cwd)
	}
	if _, err := Move(moved, other); err == nil {
		t.Error("moving onto itself should fail")
	}
	if _, err := Move(moved, "../elsewhere"); err == nil {
		t.Error("a relative target would file the session where resume never looks")
	}
}

func TestCopyToStoreLeavesOriginal(t *testing.T) {
	src := fixtureStore(t)
	dst := t.TempDir()
	s := mustOne(t, src)
	c, err := CopyTo(s, Store{Dir: dst}, absPath(s.Cwd))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{s.Path, c.Path, filepath.Join(dst, ProjectDirName(absPath(s.Cwd)), fixtureID, "subagents", "agent-1.jsonl")} {
		if _, err := os.Stat(p); err != nil {
			t.Error(err)
		}
	}
}

func TestDiscoverDedupesSharedStores(t *testing.T) {
	home := t.TempDir()
	real := filepath.Join(home, ".claude", "projects")
	os.MkdirAll(real, 0o700)
	os.MkdirAll(filepath.Join(home, ".claude-work"), 0o700)
	os.Symlink(real, filepath.Join(home, ".claude-work", "projects"))
	os.MkdirAll(filepath.Join(home, ".claude-side", "projects"), 0o700)
	os.MkdirAll(filepath.Join(home, ".claude-nothing"), 0o700)

	stores := Discover([]AccountDir{
		{Name: "personal", Dir: filepath.Join(home, ".claude")},
		{Name: "work", Dir: filepath.Join(home, ".claude-work")},
		{Name: "side", Dir: filepath.Join(home, ".claude-side")},
		{Name: "nothing", Dir: filepath.Join(home, ".claude-nothing")},
	}, []string{filepath.Join(home, "extra", "projects")})
	if len(stores) != 2 {
		t.Fatalf("got %+v, want 2 stores", stores)
	}
	if got := strings.Join(stores[0].Accounts, ","); got != "personal,work" {
		t.Errorf("shared store accounts = %s", got)
	}
}

func TestFindStrayStores(t *testing.T) {
	home := t.TempDir()
	stray := filepath.Join(home, "code", "fleet", "config", "projects")
	os.MkdirAll(filepath.Join(stray, "-x"), 0o700)
	os.WriteFile(filepath.Join(stray, "-x", fixtureID+".jsonl"), []byte("{}\n"), 0o600)
	os.MkdirAll(filepath.Join(home, "code", "app", "projects", "src"), 0o700)
	os.MkdirAll(filepath.Join(home, "Library", "x", "projects", "-y"), 0o700)
	os.WriteFile(filepath.Join(home, "Library", "x", "projects", "-y", fixtureID+".jsonl"), []byte("{}\n"), 0o600)

	got, err := FindStores(context.Background(), home)
	if err != nil || len(got) != 1 || got[0] != stray {
		t.Errorf("FindStores = %v, want [%s]", got, stray)
	}
}

// absPath turns a Unix-style test path into an absolute path on this OS.
func absPath(p string) string {
	if runtime.GOOS == "windows" {
		return `C:` + filepath.FromSlash(p)
	}
	return p
}

func mustOne(t *testing.T, dir string) Session {
	t.Helper()
	list, err := ScanStore(Store{Dir: dir}, nil)
	if err != nil || len(list) != 1 {
		t.Fatalf("scan: %v %v", list, err)
	}
	return list[0]
}

func TestExportImportRoundTrip(t *testing.T) {
	src := fixtureStore(t)
	s := mustOne(t, src)
	var buf strings.Builder
	if err := Export(s, &buf); err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	proj := absPath("/home/me/proj")
	id, err := Import(strings.NewReader(buf.String()), Store{Dir: dst}, proj, s.Cwd)
	if err != nil || id != fixtureID {
		t.Fatalf("import: %q %v", id, err)
	}
	got := mustOne(t, dst)
	if got.Project != ProjectDirName(proj) || got.Cwd != proj || got.Subagents != 1 || got.Title != "Uploader retry" {
		t.Errorf("imported %+v", got)
	}
	if _, err := Import(strings.NewReader(buf.String()), Store{Dir: dst}, proj, s.Cwd); err == nil {
		t.Error("second import should refuse to overwrite")
	}
}

func TestImportRejectsEscapingPaths(t *testing.T) {
	var buf strings.Builder
	tw := tar.NewWriter(&buf)
	tw.WriteHeader(&tar.Header{Name: "../../etc/x.jsonl", Mode: 0o600, Size: 1})
	tw.Write([]byte("x"))
	tw.Close()
	if _, err := Import(strings.NewReader(buf.String()), Store{Dir: t.TempDir()}, "/x", ""); err == nil {
		t.Error("path escaping the store was accepted")
	}
}

func TestCondenseKeepsTheEndWhenToolCallsAloneOverflow(t *testing.T) {
	var turns []Turn
	for i := range 3000 {
		turns = append(turns, Turn{Role: "tool", Text: "[Bash " + strings.Repeat("x", 150) + "]"})
		if i%100 == 0 {
			turns = append(turns, Turn{Role: "user", Text: "step " + strings.Repeat("s", 40)})
			turns = append(turns, Turn{Role: "assistant", Text: "did " + strings.Repeat("d", 300)})
		}
	}
	turns = append(turns, Turn{Role: "user", Text: "final request"}, Turn{Role: "assistant", Text: "final answer"})
	text := Condense(turns, 50000)
	if len(text) > 50000 {
		t.Fatalf("len %d over budget", len(text))
	}
	for _, want := range []string{"User: final request", "Claude: final answer"} {
		if !strings.Contains(text, want) {
			t.Errorf("lost %q from the end of the session", want)
		}
	}
	if n := strings.Count(text, "Claude: did"); n != 30 {
		t.Errorf("kept %d of 30 replies", n)
	}
}

func TestCleanStripsTerminalEscapes(t *testing.T) {
	s := Session{Title: "ok\x1b]0;pwned\x07 title", FirstPrompt: "a\x9bb\u009bc", Cwd: "/x\x1b[2J"}
	s.Clean()
	if s.Title != "ok]0;pwned title" || s.FirstPrompt != "abc" || s.Cwd != "/x[2J" {
		t.Errorf("%q %q %q", s.Title, s.FirstPrompt, s.Cwd)
	}
}

func TestPlausibleRejectsForgedRemoteRows(t *testing.T) {
	good := Session{ID: fixtureID, Path: "/home/me/.claude/projects/-x/" + fixtureID + ".jsonl", Store: "/home/me/.claude/projects"}
	if !good.Plausible() {
		t.Fatal("a normal row was rejected")
	}
	win := Session{ID: fixtureID, Path: `C:\Users\me\.claude\projects\C--x\` + fixtureID + ".jsonl", Store: `C:\Users\me\.claude\projects`}
	if !win.Plausible() {
		t.Error("a row from a Windows machine was rejected")
	}
	for name, s := range map[string]Session{
		"escape in path":  {ID: fixtureID, Path: "/x\x1b[2J/" + fixtureID + ".jsonl"},
		"other file":      {ID: fixtureID, Path: "/etc/passwd"},
		"escape in store": {ID: fixtureID, Path: good.Path, Store: "/s\x1b]0;x\x07"},
		"bad id":          {ID: "../x", Path: "/a/../x.jsonl"},
	} {
		if s.Plausible() {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestLiveSessions(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "sessions"), 0o700)
	write := func(name string, pid int, id string) {
		b := []byte(fmt.Sprintf(`{"pid":%d,"sessionId":%q,"status":"idle","name":"x","tmux":"claude-x-1:@15.%%15"}`, pid, id))
		os.WriteFile(filepath.Join(dir, "sessions", name), b, 0o600)
	}
	write("me.json", os.Getpid(), "live-id")
	write("gone.json", 999999, "dead-id")
	os.WriteFile(filepath.Join(dir, "sessions", "bad.json"), []byte("{"), 0o600)

	got := LiveSessions([]string{dir, filepath.Join(dir, "missing")})
	if l, ok := got["live-id"]; !ok || l.Status != "idle" || l.PID != os.Getpid() {
		t.Errorf("running process not found: %+v", got)
	}
	if l := got["live-id"]; l.Tmux != "claude-x-1" {
		t.Errorf("tmux session = %q, want the session name without window and pane", l.Tmux)
	}
	if _, ok := got["dead-id"]; ok {
		t.Error("a record whose process has exited counted as live")
	}
}

func TestLiveProcessesKeepsBothPanesOfOneConversation(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "sessions"), 0o700)
	for _, pid := range []int{os.Getpid(), os.Getppid()} {
		b := []byte(fmt.Sprintf(`{"pid":%d,"sessionId":"same-id","status":"idle"}`, pid))
		os.WriteFile(filepath.Join(dir, "sessions", fmt.Sprint(pid)+".json"), b, 0o600)
	}
	if got := LiveProcesses([]string{dir}); len(got) != 2 || got[0].SessionID != "same-id" || got[1].SessionID != "same-id" {
		t.Errorf("got %+v, want both processes", got)
	}
}

func TestCondenseIndentsContinuationLines(t *testing.T) {
	text := Condense([]Turn{{Role: "assistant", Text: "first\nsecond\n[not a tool]"}}, 1000)
	if text != "Claude: first\n  second\n  [not a tool]\n" {
		t.Errorf("%q", text)
	}
}

func TestFindStoresStaysOnOneFilesystem(t *testing.T) {
	home := t.TempDir()
	local := filepath.Join(home, "repo", ".tool", "projects")
	mounted := filepath.Join(home, "nas", ".tool", "projects")
	for _, d := range []string{local, mounted} {
		os.MkdirAll(filepath.Join(d, "-y"), 0o700)
		os.WriteFile(filepath.Join(d, "-y", fixtureID+".jsonl"), []byte("{}\n"), 0o600)
	}
	nas := filepath.Join(home, "nas")
	defer func(f func(string) (uint64, bool)) { deviceOf = f }(deviceOf)
	deviceOf = func(p string) (uint64, bool) {
		if p == nas || strings.HasPrefix(p, nas+string(filepath.Separator)) {
			return 2, true
		}
		return 1, true
	}

	got, err := FindStores(context.Background(), home)
	if err != nil || len(got) != 1 || got[0] != local {
		t.Errorf("FindStores = %v, want only %s", got, local)
	}
}
