package board

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"
)

// usage lines, shared by help output and argument errors.
var usage = map[string]string{
	"init":            "board init [project]          # uses git repo name when omitted",
	"project list":    "board project list [--archived]",
	"project delete":  "board project delete <name>",
	"project archive": "board project archive <name>",
	"reindex":         "board reindex [project] [--json]   # rebuild board.json from the issue files",
	"update":          "board update [--release-repo owner/repo] [--repo /path] [--no-verify] [--force]",
	"version":         "board version",
	"issue create":    "board issue create [project] --title ... [--description ... | --description-file path|-] [--assignee ...] [--priority N] [--json]",
	"issue assign":    "board issue assign [project] <issue> --assignee ... [--status ...] [--json]",
	"issue claim":     "board issue claim [project] --assignee ... [--json]   # atomically take the next todo",
	"issue update":    "board issue update [project] <issue> [--status ...] [--title ...] [--description ... | --description-file path|-] [--assignee ...] [--priority N] [--json]",
	"issue note":      "board issue note [project] <issue> (--text ... | --text-file path|-) [--author ...] [--json]",
	"issue delete":    "board issue delete [project] <issue> [--json]",
	"issue list":      "board issue list [project] [--status ...] [--assignee ...] [--sort number|priority] [--limit N] [--json]",
	"issue next":      "board issue next [project] [--json]   # highest-priority, lowest-numbered todo",
	"issue show":      "board issue show [project] <issue> [--json]",
	"watch":           "board watch [project] [--interval 2s] [--hook-cmd \"cmd\"] [--hook-timeout 30s] [--plain]",
	"completion":      "board completion <bash|zsh>   # print shell completion script",
}

var usageOrder = []string{
	"init", "project list", "project delete", "project archive", "reindex", "update", "version",
	"issue create", "issue claim", "issue assign", "issue update", "issue note", "issue delete",
	"issue list", "issue next", "issue show", "watch", "completion",
}

func usageErr(cmd string) error {
	return errors.New("usage: " + usage[cmd])
}

func Run(args []string) error {
	if len(args) == 0 {
		printUsage()
		return nil
	}
	store := NewStore()

	switch args[0] {
	case "init":
		return runInit(store, args[1:])
	case "project":
		return runProject(store, args[1:])
	case "reindex":
		return runReindex(store, args[1:])
	case "update":
		return runUpdate(args[1:])
	case "version", "--version", "-v":
		fmt.Println("board " + Version)
		return nil
	case "issue":
		return runIssue(store, args[1:])
	case "watch":
		return runWatch(store, args[1:])
	case "completion":
		return runCompletion(store, args[1:])
	case "__complete":
		return runComplete(store, args[1:])
	case "help", "-h", "--help":
		printUsage()
		return nil
	default:
		return fmt.Errorf("unknown command: %s (run: board help)", args[0])
	}
}

func outputJSON(v interface{}) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// parseArgs accepts up to maxPos positional arguments mixed with the flags in
// fs, e.g. "demo 1002 --json" or "--json demo 1002".
func parseArgs(cmd string, fs *flag.FlagSet, args []string, maxPos int) ([]string, error) {
	fs.SetOutput(io.Discard)
	var pos []string
	rest := args
	for {
		for len(rest) > 0 && (!strings.HasPrefix(rest[0], "-") || rest[0] == "-") {
			pos = append(pos, rest[0])
			rest = rest[1:]
		}
		if len(rest) == 0 {
			break
		}
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, usageErr(cmd)
			}
			return nil, fmt.Errorf("%v\nusage: %s", err, usage[cmd])
		}
		rest = fs.Args()
		if len(rest) == 0 {
			break
		}
	}
	if len(pos) > maxPos {
		return nil, usageErr(cmd)
	}
	return pos, nil
}

// issueTarget splits "[project] <issue>" positionals.
func issueTarget(cmd string, pos []string) (project, issue string, err error) {
	switch len(pos) {
	case 1:
		issue = pos[0]
	case 2:
		project, issue = pos[0], pos[1]
	default:
		return "", "", usageErr(cmd)
	}
	project, err = resolveProjectFor(cmd, project)
	return project, issue, err
}

// optionalProject resolves "[project]" positionals.
func optionalProject(cmd string, pos []string) (string, error) {
	p := ""
	if len(pos) == 1 {
		p = pos[0]
	}
	return resolveProjectFor(cmd, p)
}

func resolveProjectFor(cmd, project string) (string, error) {
	project = strings.TrimSpace(project)
	if project != "" {
		return project, nil
	}
	p, err := inferProjectFromGitRepo()
	if err != nil {
		return "", fmt.Errorf("usage: %s\n(no project given and not inside a git repo)", usage[cmd])
	}
	return p, nil
}

func flagsSet(fs *flag.FlagSet) map[string]bool {
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	return set
}

// textFromFlags returns the text from --<name> or --<name>-file (path or "-"
// for stdin), or nil when neither was given.
func textFromFlags(set map[string]bool, name, value, file string) (*string, error) {
	fileFlag := name + "-file"
	if set[name] && set[fileFlag] {
		return nil, fmt.Errorf("use only one of --%s and --%s", name, fileFlag)
	}
	if set[name] {
		return &value, nil
	}
	if !set[fileFlag] {
		return nil, nil
	}
	var b []byte
	var err error
	if file == "-" {
		b, err = io.ReadAll(os.Stdin)
	} else {
		b, err = os.ReadFile(file)
	}
	if err != nil {
		return nil, fmt.Errorf("--%s: %w", fileFlag, err)
	}
	s := string(b)
	return &s, nil
}

func runInit(store *Store, args []string) error {
	if len(args) > 1 {
		return usageErr("init")
	}
	project, err := optionalProject("init", args)
	if err != nil {
		return err
	}
	projectPath, err := store.InitProject(project)
	if err != nil {
		return err
	}
	fmt.Printf("initialized project %q at %s\n", project, projectPath)
	return nil
}

func inferProjectFromGitRepo() (string, error) {
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return "", err
	}
	root := strings.TrimSpace(string(out))
	if root == "" {
		return "", errors.New("empty git root")
	}
	project := strings.TrimSpace(filepath.Base(root))
	if project == "" || project == "." || project == string(filepath.Separator) {
		return "", errors.New("invalid git repo name")
	}
	return project, nil
}

func runProject(store *Store, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: board project <list|delete|archive> [args]")
	}
	switch args[0] {
	case "list":
		fs := flag.NewFlagSet("project list", flag.ContinueOnError)
		includeArchived := fs.Bool("archived", false, "include archived projects")
		if _, err := parseArgs("project list", fs, args[1:], 0); err != nil {
			return err
		}
		projects, err := store.ListProjects(*includeArchived)
		if err != nil {
			return err
		}
		for _, project := range projects {
			fmt.Println(project)
		}
		return nil
	case "delete":
		if len(args) != 2 {
			return usageErr("project delete")
		}
		if err := store.DeleteProject(args[1]); err != nil {
			return err
		}
		fmt.Printf("deleted project %q\n", args[1])
		return nil
	case "archive":
		if len(args) != 2 {
			return usageErr("project archive")
		}
		if err := store.ArchiveProject(args[1]); err != nil {
			return err
		}
		fmt.Printf("archived project %q\n", args[1])
		return nil
	default:
		return fmt.Errorf("unknown project command: %s", args[0])
	}
}

func runReindex(store *Store, args []string) error {
	fs := flag.NewFlagSet("reindex", flag.ContinueOnError)
	jsonOut := fs.Bool("json", false, "output machine-readable JSON")
	pos, err := parseArgs("reindex", fs, args, 1)
	if err != nil {
		return err
	}
	project, err := optionalProject("reindex", pos)
	if err != nil {
		return err
	}
	res, err := store.Reindex(project)
	if err != nil {
		return err
	}
	if *jsonOut {
		return outputJSON(res)
	}
	fmt.Printf("reindexed %q: %d added, %d updated, %d removed, %d skipped\n",
		project, len(res.Added), len(res.Updated), len(res.Removed), len(res.Skipped))
	for _, s := range res.Skipped {
		fmt.Println("  skipped " + s)
	}
	return nil
}

func runIssue(store *Store, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: board issue <create|claim|assign|update|note|delete|list|next|show> [args]")
	}
	handlers := map[string]func(*Store, []string) error{
		"create": runIssueCreate,
		"claim":  runIssueClaim,
		"assign": runIssueAssign,
		"update": runIssueUpdate,
		"note":   runIssueNote,
		"delete": runIssueDelete,
		"list":   runIssueList,
		"next":   runIssueNext,
		"show":   runIssueShow,
	}
	h, ok := handlers[args[0]]
	if !ok {
		return fmt.Errorf("unknown issue command: %s", args[0])
	}
	return h(store, args[1:])
}

func runIssueCreate(store *Store, args []string) error {
	const cmd = "issue create"
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	title := fs.String("title", "", "issue title")
	description := fs.String("description", "", "issue description")
	descriptionFile := fs.String("description-file", "", "read the description from a file, or - for stdin")
	assignee := fs.String("assignee", "", "issue assignee")
	priority := fs.Int("priority", 0, "priority; higher is pulled first by next/claim")
	jsonOut := fs.Bool("json", false, "output machine-readable JSON")
	pos, err := parseArgs(cmd, fs, args, 1)
	if err != nil {
		return err
	}
	desc, err := textFromFlags(flagsSet(fs), "description", *description, *descriptionFile)
	if err != nil {
		return err
	}
	project, err := optionalProject(cmd, pos)
	if err != nil {
		return err
	}
	in := IssueCreateInput{Title: *title, Assignee: *assignee, Priority: *priority}
	if desc != nil {
		in.Description = *desc
	}
	issue, err := store.CreateIssueWith(project, in)
	if err != nil {
		return err
	}
	if *jsonOut {
		return outputJSON(issue)
	}
	fmt.Printf("created issue %s (%s)\n", issue.ID, issue.Title)
	return nil
}

func runIssueClaim(store *Store, args []string) error {
	const cmd = "issue claim"
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	assignee := fs.String("assignee", "", "who takes the issue")
	jsonOut := fs.Bool("json", false, "output machine-readable JSON (null when nothing to claim)")
	pos, err := parseArgs(cmd, fs, args, 1)
	if err != nil {
		return err
	}
	project, err := optionalProject(cmd, pos)
	if err != nil {
		return err
	}
	issue, err := store.ClaimNextIssue(project, *assignee)
	if err != nil {
		return err
	}
	if *jsonOut {
		return outputJSON(issue)
	}
	if issue == nil {
		fmt.Println("no todo issues to claim")
		return nil
	}
	fmt.Printf("claimed issue %s (%s) for %q\n", issue.ID, issue.Title, issue.Assignee)
	return nil
}

func runIssueAssign(store *Store, args []string) error {
	const cmd = "issue assign"
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	assignee := fs.String("assignee", "", "issue assignee")
	status := fs.String("status", "", "override status (default: in_progress)")
	jsonOut := fs.Bool("json", false, "output machine-readable JSON")
	pos, err := parseArgs(cmd, fs, args, 2)
	if err != nil {
		return err
	}
	project, issueID, err := issueTarget(cmd, pos)
	if err != nil {
		return err
	}
	var statusPtr *string
	if *status != "" {
		statusPtr = status
	}
	issue, oldAssignee, err := store.AssignIssue(project, issueID, *assignee, statusPtr)
	if err != nil {
		return err
	}
	if *jsonOut {
		return outputJSON(issue)
	}
	fmt.Printf("assigned issue %s from %q to %q\n", issue.ID, oldAssignee, issue.Assignee)
	return nil
}

func runIssueUpdate(store *Store, args []string) error {
	const cmd = "issue update"
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	title := fs.String("title", "", "new title")
	status := fs.String("status", "", "new status (todo|in_progress|done|cancelled)")
	description := fs.String("description", "", "new description (replaces the whole description)")
	descriptionFile := fs.String("description-file", "", "read the new description from a file, or - for stdin")
	assignee := fs.String("assignee", "", "new assignee (empty to unassign)")
	priority := fs.Int("priority", 0, "new priority")
	jsonOut := fs.Bool("json", false, "output machine-readable JSON")
	pos, err := parseArgs(cmd, fs, args, 2)
	if err != nil {
		return err
	}
	project, issueID, err := issueTarget(cmd, pos)
	if err != nil {
		return err
	}
	set := flagsSet(fs)
	input := IssueUpdateInput{}
	if input.Description, err = textFromFlags(set, "description", *description, *descriptionFile); err != nil {
		return err
	}
	if set["title"] {
		input.Title = title
	}
	if set["status"] {
		input.Status = status
	}
	if set["assignee"] {
		input.Assignee = assignee
	}
	if set["priority"] {
		input.Priority = priority
	}
	if input == (IssueUpdateInput{}) {
		return errors.New("at least one of --title, --status, --description, --description-file, --assignee, --priority is required")
	}
	oldMeta, newMeta, err := store.UpdateIssue(project, issueID, input)
	if err != nil {
		return err
	}
	if *jsonOut {
		return outputJSON(newMeta)
	}
	if oldMeta == newMeta {
		fmt.Printf("no changes for issue %s\n", oldMeta.ID)
		return nil
	}
	fmt.Printf("updated issue %s\n", newMeta.ID)
	return nil
}

func runIssueNote(store *Store, args []string) error {
	const cmd = "issue note"
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	text := fs.String("text", "", "note text")
	textFile := fs.String("text-file", "", "read the note from a file, or - for stdin")
	author := fs.String("author", "", "who wrote the note")
	jsonOut := fs.Bool("json", false, "output machine-readable JSON")
	pos, err := parseArgs(cmd, fs, args, 2)
	if err != nil {
		return err
	}
	project, issueID, err := issueTarget(cmd, pos)
	if err != nil {
		return err
	}
	note, err := textFromFlags(flagsSet(fs), "text", *text, *textFile)
	if err != nil {
		return err
	}
	if note == nil {
		return usageErr(cmd)
	}
	issue, err := store.AddNote(project, issueID, *note, *author)
	if err != nil {
		return err
	}
	if *jsonOut {
		return outputJSON(issue)
	}
	fmt.Printf("added note to issue %s\n", issue.ID)
	return nil
}

func runIssueDelete(store *Store, args []string) error {
	const cmd = "issue delete"
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	jsonOut := fs.Bool("json", false, "output machine-readable JSON")
	pos, err := parseArgs(cmd, fs, args, 2)
	if err != nil {
		return err
	}
	project, issueID, err := issueTarget(cmd, pos)
	if err != nil {
		return err
	}
	issue, err := store.DeleteIssue(project, issueID)
	if err != nil {
		return err
	}
	if *jsonOut {
		return outputJSON(issue)
	}
	fmt.Printf("deleted issue %s\n", issue.ID)
	return nil
}

type listOptions struct {
	status   string
	assignee string
	sortBy   string
	limit    int
}

func listIssues(store *Store, project string, o listOptions) ([]IssueMeta, error) {
	if o.status != "" {
		if err := validateStatus(o.status); err != nil {
			return nil, err
		}
	}
	if o.limit < 0 {
		return nil, errors.New("limit must be >= 0")
	}
	issues, err := store.ListIssues(project)
	if err != nil {
		return nil, err
	}
	filtered := make([]IssueMeta, 0, len(issues))
	for _, issue := range issues {
		if o.status != "" && issue.Status != o.status {
			continue
		}
		if o.assignee != "" && issue.Assignee != o.assignee {
			continue
		}
		filtered = append(filtered, issue)
	}
	switch o.sortBy {
	case "", "number":
	case "priority":
		SortByPriority(filtered)
	default:
		return nil, fmt.Errorf("invalid --sort %q (allowed: number, priority)", o.sortBy)
	}
	if o.limit > 0 && len(filtered) > o.limit {
		filtered = filtered[:o.limit]
	}
	return filtered, nil
}

func printIssueTable(issues []IssueMeta) error {
	w := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(w, "NUMBER\tID\tSTATUS\tPRIORITY\tASSIGNEE\tTITLE")
	for _, issue := range issues {
		fmt.Fprintf(w, "%d\t%s\t%s\t%d\t%s\t%s\n", issue.Number, issue.ID, issue.Status, issue.Priority, issue.Assignee, issue.Title)
	}
	return w.Flush()
}

func runIssueList(store *Store, args []string) error {
	const cmd = "issue list"
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	var o listOptions
	fs.StringVar(&o.status, "status", "", "filter by status (todo|in_progress|done|cancelled)")
	fs.StringVar(&o.assignee, "assignee", "", "filter by assignee")
	fs.StringVar(&o.sortBy, "sort", "number", "sort order: number or priority")
	fs.IntVar(&o.limit, "limit", 0, "max number of issues to show (0 means no limit)")
	jsonOut := fs.Bool("json", false, "output machine-readable JSON")
	pos, err := parseArgs(cmd, fs, args, 1)
	if err != nil {
		return err
	}
	project, err := optionalProject(cmd, pos)
	if err != nil {
		return err
	}
	issues, err := listIssues(store, project, o)
	if err != nil {
		return err
	}
	if *jsonOut {
		return outputJSON(issues)
	}
	return printIssueTable(issues)
}

func runIssueNext(store *Store, args []string) error {
	const cmd = "issue next"
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	jsonOut := fs.Bool("json", false, "output machine-readable JSON (an array of 0 or 1)")
	pos, err := parseArgs(cmd, fs, args, 1)
	if err != nil {
		return err
	}
	project, err := optionalProject(cmd, pos)
	if err != nil {
		return err
	}
	issues, err := listIssues(store, project, listOptions{status: StatusTodo, sortBy: "priority", limit: 1})
	if err != nil {
		return err
	}
	if *jsonOut {
		return outputJSON(issues)
	}
	return printIssueTable(issues)
}

func runIssueShow(store *Store, args []string) error {
	const cmd = "issue show"
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	jsonOut := fs.Bool("json", false, "output machine-readable JSON")
	pos, err := parseArgs(cmd, fs, args, 2)
	if err != nil {
		return err
	}
	project, issueID, err := issueTarget(cmd, pos)
	if err != nil {
		return err
	}
	doc, meta, err := store.GetIssue(project, issueID)
	if err != nil {
		return err
	}
	if *jsonOut {
		return outputJSON(IssueShowOutput{IssueDoc: doc, File: meta.File})
	}
	fmt.Printf("id: %s\n", doc.ID)
	fmt.Printf("number: %d\n", doc.Number)
	fmt.Printf("title: %s\n", doc.Title)
	fmt.Printf("status: %s\n", doc.Status)
	fmt.Printf("assignee: %s\n", doc.Assignee)
	fmt.Printf("priority: %d\n", doc.Priority)
	fmt.Printf("file: %s\n", meta.File)
	fmt.Printf("created_at: %s\n", doc.CreatedAt.Format(time.RFC3339))
	fmt.Printf("updated_at: %s\n", doc.UpdatedAt.Format(time.RFC3339))
	fmt.Println("---")
	fmt.Println(doc.Description)
	return nil
}

func runWatch(store *Store, args []string) error {
	const cmd = "watch"
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	interval := fs.Duration("interval", 2*time.Second, "poll interval (e.g. 2s)")
	hookCmd := fs.String("hook-cmd", "", "shell command to run per event; event JSON is provided via stdin")
	hookTimeout := fs.Duration("hook-timeout", defaultHookTimeout, "kill a hook that runs longer than this")
	plain := fs.Bool("plain", false, "disable interactive TUI mode")
	pos, err := parseArgs(cmd, fs, args, 1)
	if err != nil {
		return err
	}
	project, err := optionalProject(cmd, pos)
	if err != nil {
		return err
	}
	cfg := WatchConfig{
		Project:     project,
		Interval:    *interval,
		HookCmd:     *hookCmd,
		HookTimeout: *hookTimeout,
		EnableMap:   DefaultEnabledEventTypes,
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if !*plain && isTerminal(os.Stdin) && isTerminal(os.Stdout) {
		return WatchTUI(ctx, store, cfg)
	}
	fmt.Printf("watching project %q (poll interval %s)\n", project, interval.String())
	if *hookCmd != "" {
		fmt.Printf("hook command enabled: %s\n", *hookCmd)
	}
	return Watch(ctx, store, cfg)
}

func printUsage() {
	fmt.Println("board - local trello-like board for agents")
	fmt.Println("")
	fmt.Println("Commands:")
	for _, k := range usageOrder {
		fmt.Println("  " + usage[k])
	}
	fmt.Println("")
	fmt.Println("<issue> is the full id (DEMO_1002_api_login), the short id (DEMO_1002) or the number (1002).")
}
