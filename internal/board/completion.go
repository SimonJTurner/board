package board

import (
	"fmt"
	"sort"
	"strings"
)

const (
	compShellBash = "bash"
	compShellZsh  = "zsh"
)

func runCompletion(store *Store, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: board completion <bash|zsh>")
	}
	shell := strings.TrimSpace(strings.ToLower(args[0]))
	switch shell {
	case compShellBash:
		fmt.Print(completionScriptBash())
		return nil
	case compShellZsh:
		fmt.Print(completionScriptZsh())
		return nil
	default:
		return fmt.Errorf("unsupported shell %q (use bash or zsh)", shell)
	}
}

func runComplete(store *Store, args []string) error {
	// args: shell, comp_line, comp_cword (shell unused, both bash and zsh use same protocol)
	if len(args) < 3 {
		return nil
	}
	compLine := args[1]
	compCwordStr := args[2]
	var compCword int
	if _, err := fmt.Sscanf(compCwordStr, "%d", &compCword); err != nil {
		return nil
	}
	words := splitCompLine(compLine)
	if compCword < 0 || compCword > len(words) {
		return nil
	}
	prefix := ""
	if compCword < len(words) {
		prefix = words[compCword]
	}

	candidates := completeWords(store, words, compCword, prefix)
	for _, c := range candidates {
		if strings.HasPrefix(c, prefix) {
			fmt.Println(c)
		}
	}
	return nil
}

func splitCompLine(line string) []string {
	var out []string
	for _, s := range strings.Fields(line) {
		out = append(out, strings.TrimSpace(s))
	}
	return out
}

var statusValues = []string{StatusTodo, StatusInProgress, StatusDone, StatusCancelled}

// issueSubFlags lists the flags of each issue subcommand for completion.
var issueSubFlags = map[string][]string{
	"create": {"--title", "--description", "--description-file", "--assignee", "--priority", "--json"},
	"claim":  {"--assignee", "--json"},
	"assign": {"--assignee", "--status", "--json"},
	"update": {"--title", "--status", "--description", "--description-file", "--assignee", "--priority", "--json"},
	"note":   {"--text", "--text-file", "--author", "--json"},
	"delete": {"--json"},
	"list":   {"--status", "--assignee", "--sort", "--limit", "--json"},
	"next":   {"--json"},
	"show":   {"--json"},
}

// issueSubTakesID reports whether an issue subcommand takes "[project] <issue>".
var issueSubTakesID = map[string]bool{"assign": true, "update": true, "note": true, "delete": true, "show": true}

func completeWords(store *Store, words []string, cword int, prefix string) []string {
	// words[0] is "board", words[1] is subcommand, etc.
	if cword <= 0 {
		return nil
	}
	if cword == 1 {
		return filterPrefix([]string{"init", "project", "reindex", "update", "version", "issue", "watch", "completion", "help"}, prefix)
	}
	prevWord := ""
	if cword-1 < len(words) {
		prevWord = words[cword-1]
	}
	switch words[1] {
	case "init":
		return nil
	case "reindex":
		if cword == 2 {
			return filterPrefix(append(projectList(store), "--json"), prefix)
		}
		return nil
	case "project":
		if cword == 2 {
			return filterPrefix([]string{"list", "delete", "archive"}, prefix)
		}
		if cword == 3 && (words[2] == "delete" || words[2] == "archive") {
			return filterPrefix(projectList(store), prefix)
		}
		if cword == 3 && words[2] == "list" {
			return filterPrefix([]string{"--archived"}, prefix)
		}
		return nil
	case "update":
		return filterPrefix([]string{"--repo", "--release-repo", "--no-verify", "--force"}, prefix)
	case "completion":
		if cword == 2 {
			return filterPrefix([]string{compShellBash, compShellZsh}, prefix)
		}
		return nil
	case "issue":
		if cword == 2 {
			return filterPrefix([]string{"create", "claim", "assign", "update", "note", "delete", "list", "next", "show"}, prefix)
		}
		sub := words[2]
		flags, ok := issueSubFlags[sub]
		if !ok {
			return nil
		}
		if prevWord == "--status" {
			return filterPrefix(statusValues, prefix)
		}
		if prevWord == "--sort" {
			return filterPrefix([]string{"number", "priority"}, prefix)
		}
		if cword == 3 {
			out := append([]string(nil), projectList(store)...)
			if issueSubTakesID[sub] {
				out = append(out, issueIDsForProjects(store, nil)...)
			}
			return filterPrefix(append(out, flags...), prefix)
		}
		if cword == 4 && issueSubTakesID[sub] && sliceContains(projectList(store), words[3]) {
			return filterPrefix(issueIDsForProject(store, words[3]), prefix)
		}
		return filterPrefix(flags, prefix)
	case "watch":
		if cword == 2 {
			return filterPrefix(append(projectList(store), "--interval", "--hook-cmd", "--hook-timeout", "--plain"), prefix)
		}
		return filterPrefix([]string{"--interval", "--hook-cmd", "--hook-timeout", "--plain"}, prefix)
	}
	return nil
}

// projectList returns active (non-archived) projects for completion.
func projectList(store *Store) []string {
	list, err := store.ListProjects(false)
	if err != nil {
		return nil
	}
	return list
}

func issueIDsForProject(store *Store, project string) []string {
	issues, err := store.ListIssues(project)
	if err != nil {
		return nil
	}
	ids := make([]string, 0, len(issues))
	for _, m := range issues {
		ids = append(ids, m.ID)
	}
	sort.Strings(ids)
	return ids
}

func issueIDsForProjects(store *Store, projects []string) []string {
	if projects == nil {
		projects = projectList(store)
	}
	seen := make(map[string]bool)
	for _, p := range projects {
		for _, id := range issueIDsForProject(store, p) {
			seen[id] = true
		}
	}
	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func sliceContains(slice []string, x string) bool {
	for _, s := range slice {
		if s == x {
			return true
		}
	}
	return false
}

func filterPrefix(candidates []string, prefix string) []string {
	if prefix == "" {
		return candidates
	}
	var out []string
	for _, c := range candidates {
		if strings.HasPrefix(c, prefix) {
			out = append(out, c)
		}
	}
	return out
}

func completionScriptBash() string {
	return `# board bash completion
_board() {
  local cur
  COMPREPLY=()
  cur="${COMP_WORDS[COMP_CWORD]}"
  local comp_line="${COMP_LINE}"
  local comp_cword="${COMP_CWORD}"
  local IFS=$'\n'
  COMPREPLY=($(board __complete bash "$comp_line" "$comp_cword" 2>/dev/null))
  return 0
}
complete -o default -F _board board
`
}

func completionScriptZsh() string {
	return `# board zsh completion
_board() {
  local line cword reply
  line="${words[*]}"
  cword=$((CURRENT - 1))
  reply=($(board __complete bash "$line" "$cword" 2>/dev/null))
  [[ $#reply -gt 0 ]] && compadd -a reply
}
compdef _board board
`
}
