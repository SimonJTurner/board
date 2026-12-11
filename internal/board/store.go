package board

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	boardDirName       = ".board"
	boardFileName      = "board.json"
	archiveDirName     = "_archive"
	startingIssueValue = 1001
	storageDirEnv      = "BOARD_STORAGE_DIR"
	maxProjectNameLen  = 128
)

var multiUnderscore = regexp.MustCompile(`_+`)

// Store reads and writes boards under a single storage root, resolved once at
// construction from BOARD_STORAGE_DIR or ~/.board.
type Store struct {
	root    string
	rootErr error
}

func NewStore() *Store {
	root, err := resolveStorageRoot()
	return &Store{root: root, rootErr: err}
}

// resolveStorageRoot returns BOARD_STORAGE_DIR when set (it must be absolute),
// otherwise ~/.board.
func resolveStorageRoot() (string, error) {
	if dir := os.Getenv(storageDirEnv); dir != "" {
		if !filepath.IsAbs(dir) {
			return "", fmt.Errorf("%s must be an absolute path, got: %s", storageDirEnv, dir)
		}
		return filepath.Clean(dir), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, boardDirName), nil
}

func (s *Store) storageRoot() (string, error) {
	return s.root, s.rootErr
}

// ValidateProjectName rejects names that could escape the storage root or
// collide with reserved entries: path separators, a leading "." (".", "..",
// hidden dirs), a leading "_" (reserved, e.g. "_archive") and control characters.
func ValidateProjectName(project string) error {
	if project == "" {
		return errors.New("project is required")
	}
	if len(project) > maxProjectNameLen {
		return fmt.Errorf("project name is longer than %d characters", maxProjectNameLen)
	}
	if strings.ContainsAny(project, `/\`) {
		return fmt.Errorf("invalid project name %q: must not contain path separators", project)
	}
	if strings.HasPrefix(project, ".") || strings.HasPrefix(project, "_") {
		return fmt.Errorf("invalid project name %q: must not start with '.' or '_'", project)
	}
	for _, r := range project {
		if unicode.IsControl(r) {
			return fmt.Errorf("invalid project name %q: must not contain control characters", project)
		}
	}
	return nil
}

// validateSingleLine rejects values that would break the issue front matter.
func validateSingleLine(field, v string) error {
	if strings.ContainsAny(v, "\r\n") {
		return fmt.Errorf("%s must be a single line", field)
	}
	return nil
}

func (s *Store) InitProject(project string) (string, error) {
	project = strings.TrimSpace(project)
	projectPath, err := s.projectPath(project)
	if err != nil {
		return "", err
	}
	root, _ := s.storageRoot()
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", err
	}
	// Mkdir (not MkdirAll) so two concurrent inits cannot both succeed.
	if err := os.Mkdir(projectPath, 0o755); err != nil {
		if errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("project already exists: %s", project)
		}
		return "", err
	}
	meta := BoardMeta{
		Project:         project,
		ProjectSlug:     projectSlug(project),
		Version:         1,
		NextIssueNumber: startingIssueValue,
		Issues:          []IssueMeta{},
	}
	if err := s.writeBoard(projectPath, meta); err != nil {
		return "", err
	}
	return projectPath, nil
}

// IssueCreateInput holds the fields for a new issue.
type IssueCreateInput struct {
	Title       string
	Description string
	Assignee    string
	Priority    int
}

func (s *Store) CreateIssue(project, title, description, assignee string) (IssueMeta, error) {
	return s.CreateIssueWith(project, IssueCreateInput{Title: title, Description: description, Assignee: assignee})
}

func (s *Store) CreateIssueWith(project string, in IssueCreateInput) (IssueMeta, error) {
	title := strings.TrimSpace(in.Title)
	assignee := strings.TrimSpace(in.Assignee)
	if title == "" {
		return IssueMeta{}, errors.New("title is required")
	}
	if err := validateSingleLine("title", title); err != nil {
		return IssueMeta{}, err
	}
	if err := validateSingleLine("assignee", assignee); err != nil {
		return IssueMeta{}, err
	}
	var out IssueMeta
	err := s.mutate(project, func(projectPath string, meta *BoardMeta) error {
		now := time.Now().UTC()
		number := meta.NextIssueNumber
		id := fmt.Sprintf("%s_%d_%s", meta.ProjectSlug, number, normalizeToken(title))
		filename := id + ".md"
		doc := IssueDoc{
			ID:          id,
			Number:      number,
			Title:       title,
			Status:      StatusTodo,
			Assignee:    assignee,
			Priority:    in.Priority,
			CreatedAt:   now,
			UpdatedAt:   now,
			Description: in.Description,
		}
		if err := s.writeIssue(projectPath, filename, doc); err != nil {
			return err
		}
		out = metaFromDoc(doc, filename)
		meta.Issues = append(meta.Issues, out)
		meta.NextIssueNumber++
		return nil
	})
	return out, err
}

func (s *Store) AssignIssue(project, id, assignee string, status *string) (IssueMeta, string, error) {
	assignee = strings.TrimSpace(assignee)
	if assignee == "" {
		return IssueMeta{}, "", errors.New("assignee is required")
	}
	if err := validateSingleLine("assignee", assignee); err != nil {
		return IssueMeta{}, "", err
	}
	newStatus := StatusInProgress
	if status != nil && strings.TrimSpace(*status) != "" {
		newStatus = strings.TrimSpace(*status)
		if err := validateStatus(newStatus); err != nil {
			return IssueMeta{}, "", err
		}
	}
	var out IssueMeta
	var oldAssignee string
	err := s.mutate(project, func(projectPath string, meta *BoardMeta) error {
		idx, err := findIssueIndex(meta.Issues, id)
		if err != nil {
			return issueLookupErr(project, id, err)
		}
		m := meta.Issues[idx]
		doc, err := s.readIssue(projectPath, m.File)
		if err != nil {
			return err
		}
		if doc.Assignee == assignee {
			return fmt.Errorf("issue %q is already assigned to %q", m.ID, assignee)
		}
		if doc.Assignee != "" {
			return fmt.Errorf("issue is already assigned to %q", doc.Assignee)
		}
		oldAssignee = doc.Assignee
		doc.Assignee = assignee
		doc.Status = newStatus
		doc.UpdatedAt = time.Now().UTC()
		if err := s.writeIssue(projectPath, m.File, doc); err != nil {
			return err
		}
		out = metaFromDoc(doc, m.File)
		meta.Issues[idx] = out
		return nil
	})
	return out, oldAssignee, err
}

// ClaimNextIssue atomically picks the next unassigned (or already-ours) todo
// issue, assigns it and moves it to in_progress. It returns nil when there is
// nothing to claim.
func (s *Store) ClaimNextIssue(project, assignee string) (*IssueMeta, error) {
	assignee = strings.TrimSpace(assignee)
	if assignee == "" {
		return nil, errors.New("assignee is required")
	}
	if err := validateSingleLine("assignee", assignee); err != nil {
		return nil, err
	}
	var out *IssueMeta
	err := s.mutate(project, func(projectPath string, meta *BoardMeta) error {
		candidates := make([]IssueMeta, 0)
		for _, m := range meta.Issues {
			if m.Status == StatusTodo && (m.Assignee == "" || m.Assignee == assignee) {
				candidates = append(candidates, m)
			}
		}
		if len(candidates) == 0 {
			return nil
		}
		SortByPriority(candidates)
		idx, _ := findIssueIndex(meta.Issues, candidates[0].ID)
		m := meta.Issues[idx]
		doc, err := s.readIssue(projectPath, m.File)
		if err != nil {
			return err
		}
		doc.Assignee = assignee
		doc.Status = StatusInProgress
		doc.UpdatedAt = time.Now().UTC()
		if err := s.writeIssue(projectPath, m.File, doc); err != nil {
			return err
		}
		claimed := metaFromDoc(doc, m.File)
		meta.Issues[idx] = claimed
		out = &claimed
		return nil
	})
	return out, err
}

type IssueUpdateInput struct {
	Title       *string
	Status      *string
	Description *string
	Assignee    *string
	Priority    *int
}

func (s *Store) UpdateIssue(project, id string, updates IssueUpdateInput) (IssueMeta, IssueMeta, error) {
	var old, newMeta IssueMeta
	err := s.mutate(project, func(projectPath string, meta *BoardMeta) error {
		idx, err := findIssueIndex(meta.Issues, id)
		if err != nil {
			return issueLookupErr(project, id, err)
		}
		old = meta.Issues[idx]
		newMeta = old
		doc, err := s.readIssue(projectPath, old.File)
		if err != nil {
			return err
		}
		changed := false
		if updates.Title != nil {
			t := strings.TrimSpace(*updates.Title)
			if t == "" {
				return errors.New("title cannot be empty")
			}
			if err := validateSingleLine("title", t); err != nil {
				return err
			}
			if t != doc.Title {
				doc.Title = t
				changed = true
			}
		}
		if updates.Status != nil {
			st := strings.TrimSpace(*updates.Status)
			if err := validateStatus(st); err != nil {
				return err
			}
			if st != doc.Status {
				doc.Status = st
				changed = true
			}
		}
		if updates.Description != nil && *updates.Description != doc.Description {
			doc.Description = *updates.Description
			changed = true
		}
		if updates.Assignee != nil {
			a := strings.TrimSpace(*updates.Assignee)
			if err := validateSingleLine("assignee", a); err != nil {
				return err
			}
			if a != doc.Assignee {
				doc.Assignee = a
				changed = true
			}
		}
		if updates.Priority != nil && *updates.Priority != doc.Priority {
			doc.Priority = *updates.Priority
			changed = true
		}
		if !changed {
			return errNoChange
		}
		doc.UpdatedAt = time.Now().UTC()
		if err := s.writeIssue(projectPath, old.File, doc); err != nil {
			return err
		}
		newMeta = metaFromDoc(doc, old.File)
		meta.Issues[idx] = newMeta
		return nil
	})
	if errors.Is(err, errNoChange) {
		return old, old, nil
	}
	return old, newMeta, err
}

// AddNote appends a timestamped note to the end of an issue's description.
func (s *Store) AddNote(project, id, text, author string) (IssueMeta, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return IssueMeta{}, errors.New("note text is required")
	}
	author = strings.TrimSpace(author)
	if err := validateSingleLine("author", author); err != nil {
		return IssueMeta{}, err
	}
	var out IssueMeta
	err := s.mutate(project, func(projectPath string, meta *BoardMeta) error {
		idx, err := findIssueIndex(meta.Issues, id)
		if err != nil {
			return issueLookupErr(project, id, err)
		}
		m := meta.Issues[idx]
		doc, err := s.readIssue(projectPath, m.File)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		heading := "## Note " + now.Format(time.RFC3339)
		if author != "" {
			heading += " (" + author + ")"
		}
		desc := strings.TrimRight(doc.Description, "\n")
		if desc != "" {
			desc += "\n\n"
		}
		doc.Description = desc + heading + "\n\n" + text
		doc.UpdatedAt = now
		if err := s.writeIssue(projectPath, m.File, doc); err != nil {
			return err
		}
		out = metaFromDoc(doc, m.File)
		meta.Issues[idx] = out
		return nil
	})
	return out, err
}

// DeleteIssue removes an issue's file and its index entry. Issue numbers are
// never reused.
func (s *Store) DeleteIssue(project, id string) (IssueMeta, error) {
	var out IssueMeta
	err := s.mutate(project, func(projectPath string, meta *BoardMeta) error {
		idx, err := findIssueIndex(meta.Issues, id)
		if err != nil {
			return issueLookupErr(project, id, err)
		}
		out = meta.Issues[idx]
		if err := os.Remove(filepath.Join(projectPath, out.File)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		meta.Issues = append(meta.Issues[:idx], meta.Issues[idx+1:]...)
		return nil
	})
	return out, err
}

// ReindexResult summarises what Reindex changed.
type ReindexResult struct {
	Added   []string `json:"added"`
	Updated []string `json:"updated"`
	Removed []string `json:"removed"`
	Skipped []string `json:"skipped"`
}

// Reindex rebuilds board.json from the issue markdown files, picking up hand
// edits and files the index lost track of.
func (s *Store) Reindex(project string) (ReindexResult, error) {
	res := ReindexResult{Added: []string{}, Updated: []string{}, Removed: []string{}, Skipped: []string{}}
	err := s.mutate(project, func(projectPath string, meta *BoardMeta) error {
		entries, err := os.ReadDir(projectPath)
		if err != nil {
			return err
		}
		oldByFile := make(map[string]IssueMeta, len(meta.Issues))
		for _, m := range meta.Issues {
			oldByFile[m.File] = m
		}
		issues := make([]IssueMeta, 0, len(entries))
		seenIDs := map[string]bool{}
		maxNumber := 0
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || !strings.HasSuffix(name, ".md") {
				continue
			}
			doc, err := s.readIssue(projectPath, name)
			if err != nil {
				res.Skipped = append(res.Skipped, fmt.Sprintf("%s: %v", name, err))
				continue
			}
			if seenIDs[doc.ID] {
				res.Skipped = append(res.Skipped, fmt.Sprintf("%s: duplicate id %s", name, doc.ID))
				continue
			}
			seenIDs[doc.ID] = true
			m := metaFromDoc(doc, name)
			if old, ok := oldByFile[name]; !ok {
				res.Added = append(res.Added, m.ID)
			} else {
				if old.UpdatedAt.Equal(m.UpdatedAt) && old != m {
					// Hand edits keep the file's updated_at; bump it so watchers see a change.
					m.UpdatedAt = time.Now().UTC()
				}
				if old != m {
					res.Updated = append(res.Updated, m.ID)
				}
				delete(oldByFile, name)
			}
			if m.Number > maxNumber {
				maxNumber = m.Number
			}
			issues = append(issues, m)
		}
		for _, old := range oldByFile {
			res.Removed = append(res.Removed, old.ID)
		}
		sort.Slice(issues, func(i, j int) bool { return issues[i].Number < issues[j].Number })
		meta.Issues = issues
		if maxNumber >= meta.NextIssueNumber {
			meta.NextIssueNumber = maxNumber + 1
		}
		sort.Strings(res.Added)
		sort.Strings(res.Updated)
		sort.Strings(res.Removed)
		return nil
	})
	return res, err
}

func (s *Store) ListIssues(project string) ([]IssueMeta, error) {
	_, meta, err := s.loadBoard(project)
	if err != nil {
		return nil, err
	}
	issues := make([]IssueMeta, len(meta.Issues))
	copy(issues, meta.Issues)
	sort.Slice(issues, func(i, j int) bool {
		return issues[i].Number < issues[j].Number
	})
	return issues, nil
}

// SortByPriority orders issues by priority (highest first), then number.
func SortByPriority(issues []IssueMeta) {
	sort.SliceStable(issues, func(i, j int) bool {
		if issues[i].Priority != issues[j].Priority {
			return issues[i].Priority > issues[j].Priority
		}
		return issues[i].Number < issues[j].Number
	})
}

func (s *Store) LoadBoard(project string) (BoardMeta, error) {
	_, meta, err := s.loadBoard(project)
	return meta, err
}

func (s *Store) ListProjects(includeArchived bool) ([]string, error) {
	root, err := s.storageRoot()
	if err != nil {
		return nil, err
	}
	projects, err := listBoardDirs(root)
	if err != nil {
		return nil, err
	}
	if includeArchived {
		archives, err := listBoardDirs(filepath.Join(root, archiveDirName))
		if err != nil {
			return nil, err
		}
		projects = append(projects, archives...)
		sort.Strings(projects)
	}
	return projects, nil
}

// listBoardDirs returns the subdirectories of dir that hold a board.json.
func listBoardDirs(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []string{}, nil
		}
		return nil, err
	}
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == archiveDirName {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, entry.Name(), boardFileName)); err == nil {
			out = append(out, entry.Name())
		}
	}
	sort.Strings(out)
	return out, nil
}

func (s *Store) ArchiveProject(project string) error {
	projectPath, err := s.existingProjectPath(project)
	if err != nil {
		return err
	}
	root, _ := s.storageRoot()
	archiveRoot := filepath.Join(root, archiveDirName)
	if err := os.MkdirAll(archiveRoot, 0o755); err != nil {
		return err
	}
	dest := filepath.Join(archiveRoot, filepath.Base(projectPath))
	if _, err := os.Stat(dest); err == nil {
		return fmt.Errorf("archive already contains %s", project)
	}
	return os.Rename(projectPath, dest)
}

func (s *Store) DeleteProject(project string) error {
	projectPath, err := s.existingProjectPath(project)
	if err != nil {
		return err
	}
	return os.RemoveAll(projectPath)
}

// existingProjectPath resolves a project that must exist and hold a board.json,
// so destructive commands never act on arbitrary directories.
func (s *Store) existingProjectPath(project string) (string, error) {
	projectPath, err := s.projectPath(project)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(s.boardPath(projectPath)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("project not found: %s", project)
		}
		return "", err
	}
	return projectPath, nil
}

func (s *Store) GetIssue(project, id string) (IssueDoc, IssueMeta, error) {
	projectPath, meta, err := s.loadBoard(project)
	if err != nil {
		return IssueDoc{}, IssueMeta{}, err
	}
	idx, err := findIssueIndex(meta.Issues, id)
	if err != nil {
		return IssueDoc{}, IssueMeta{}, issueLookupErr(project, id, err)
	}
	m := meta.Issues[idx]
	doc, err := s.readIssue(projectPath, m.File)
	if err != nil {
		return IssueDoc{}, IssueMeta{}, err
	}
	return doc, m, nil
}

func (s *Store) GetIssueFilePath(project, id string) (string, error) {
	projectPath, meta, err := s.loadBoard(project)
	if err != nil {
		return "", err
	}
	idx, err := findIssueIndex(meta.Issues, id)
	if err != nil {
		return "", issueLookupErr(project, id, err)
	}
	return filepath.Join(projectPath, meta.Issues[idx].File), nil
}

var errNoChange = errors.New("no change")

// mutate loads the board under the project lock, lets fn change it, and writes
// it back unless fn returns an error.
func (s *Store) mutate(project string, fn func(projectPath string, meta *BoardMeta) error) error {
	projectPath, _, err := s.loadBoard(project)
	if err != nil {
		return err
	}
	return withProjectLock(projectPath, func() error {
		meta, err := s.readBoard(projectPath)
		if err != nil {
			return err
		}
		if err := fn(projectPath, &meta); err != nil {
			return err
		}
		return s.writeBoard(projectPath, meta)
	})
}

func (s *Store) loadBoard(project string) (string, BoardMeta, error) {
	projectPath, err := s.projectPath(project)
	if err != nil {
		return "", BoardMeta{}, err
	}
	meta, err := s.readBoard(projectPath)
	if err != nil {
		if os.IsNotExist(err) {
			return "", BoardMeta{}, s.projectNotFoundErr(project, err)
		}
		return "", BoardMeta{}, err
	}
	return projectPath, meta, nil
}

// projectNotFoundErr returns a user-friendly error when the project is missing,
// or the raw error when BOARD_DEBUG is set. It includes the list of available boards.
func (s *Store) projectNotFoundErr(project string, underlying error) error {
	if os.Getenv("BOARD_DEBUG") != "" {
		return underlying
	}
	msg := fmt.Sprintf("project %q not found; run: board init %s", project, project)
	projects, err := s.ListProjects(false)
	if err == nil && len(projects) > 0 {
		msg += fmt.Sprintf("\nAvailable boards: %s", strings.Join(projects, ", "))
	}
	return errors.New(msg)
}

func issueLookupErr(project, id string, err error) error {
	if errors.Is(err, errIssueNotFound) {
		return fmt.Errorf("issue %q not found in project %q; list issues with: board issue list %s", id, project, project)
	}
	return err
}

func (s *Store) projectPath(project string) (string, error) {
	root, err := s.storageRoot()
	if err != nil {
		return "", err
	}
	project = strings.TrimSpace(project)
	if err := ValidateProjectName(project); err != nil {
		return "", err
	}
	p := filepath.Join(root, project)
	if filepath.Dir(p) != root {
		return "", fmt.Errorf("invalid project name %q", project)
	}
	return p, nil
}

func (s *Store) boardPath(projectPath string) string {
	return filepath.Join(projectPath, boardFileName)
}

func (s *Store) readBoard(projectPath string) (BoardMeta, error) {
	b, err := os.ReadFile(s.boardPath(projectPath))
	if err != nil {
		return BoardMeta{}, err
	}
	var meta BoardMeta
	if err := json.Unmarshal(b, &meta); err != nil {
		return BoardMeta{}, fmt.Errorf("corrupt %s: %w", s.boardPath(projectPath), err)
	}
	return meta, nil
}

func (s *Store) writeBoard(projectPath string, meta BoardMeta) error {
	b, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return atomicWrite(s.boardPath(projectPath), b, 0o644)
}

func (s *Store) readIssue(projectPath, file string) (IssueDoc, error) {
	b, err := os.ReadFile(filepath.Join(projectPath, file))
	if err != nil {
		return IssueDoc{}, err
	}
	return parseIssueMarkdown(string(b))
}

func (s *Store) writeIssue(projectPath, file string, doc IssueDoc) error {
	return atomicWrite(filepath.Join(projectPath, file), []byte(formatIssueMarkdown(doc)), 0o644)
}

// atomicWrite writes to a uniquely named temp file in the same directory,
// fsyncs it, then renames it over path.
func atomicWrite(path string, b []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Chmod(tmpName, perm); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		cleanup()
		return err
	}
	return nil
}

var errIssueNotFound = errors.New("issue not found")

// findIssueIndex resolves an issue reference: the full ID (DEMO_1002_api_login),
// its number (1002 or #1002), or the ID without its title slug (DEMO_1002).
func findIssueIndex(issues []IssueMeta, ref string) (int, error) {
	ref = strings.TrimSpace(ref)
	for i := range issues {
		if issues[i].ID == ref {
			return i, nil
		}
	}
	if n, err := strconv.Atoi(strings.TrimPrefix(ref, "#")); err == nil {
		for i := range issues {
			if issues[i].Number == n {
				return i, nil
			}
		}
		return -1, errIssueNotFound
	}
	for i := range issues {
		if shortID(issues[i]) == ref {
			return i, nil
		}
	}
	return -1, errIssueNotFound
}

// shortID is an issue ID without its title slug, e.g. DEMO_1002.
func shortID(m IssueMeta) string {
	marker := "_" + strconv.Itoa(m.Number) + "_"
	if i := strings.Index(m.ID, marker); i >= 0 {
		return m.ID[:i+len(marker)-1]
	}
	return m.ID
}

func metaFromDoc(doc IssueDoc, file string) IssueMeta {
	return IssueMeta{
		ID:                  doc.ID,
		Number:              doc.Number,
		File:                file,
		Title:               doc.Title,
		Status:              doc.Status,
		Assignee:            doc.Assignee,
		Priority:            doc.Priority,
		DescriptionChecksum: checksum(doc.Description),
		UpdatedAt:           doc.UpdatedAt,
	}
}

func validateStatus(st string) error {
	if !AllowedStatuses[st] {
		return fmt.Errorf("invalid status %q (allowed: todo, in_progress, done, cancelled)", st)
	}
	return nil
}

func normalizeToken(input string) string {
	input = strings.TrimSpace(strings.ToLower(input))
	var b strings.Builder
	for _, r := range input {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	out = multiUnderscore.ReplaceAllString(out, "_")
	if out == "" {
		return "untitled"
	}
	return out
}

func projectSlug(project string) string {
	return strings.ToUpper(normalizeToken(project))
}

func checksum(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func parseIssueMarkdown(content string) (IssueDoc, error) {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	if !strings.HasPrefix(content, "---\n") {
		return IssueDoc{}, errors.New("issue markdown missing front matter start")
	}
	parts := strings.SplitN(content, "\n---\n", 2)
	if len(parts) != 2 {
		return IssueDoc{}, errors.New("issue markdown missing front matter delimiter")
	}
	head := strings.TrimPrefix(parts[0], "---\n")
	body := strings.TrimSuffix(parts[1], "\n")
	fields := map[string]string{}
	for _, line := range strings.Split(head, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		kv := strings.SplitN(line, ":", 2)
		if len(kv) != 2 {
			continue
		}
		key := strings.TrimSpace(kv[0])
		if _, dup := fields[key]; dup {
			return IssueDoc{}, fmt.Errorf("issue markdown has duplicate field %q", key)
		}
		fields[key] = strings.TrimSpace(kv[1])
	}

	if fields["id"] == "" {
		return IssueDoc{}, errors.New("issue markdown missing id")
	}
	if fields["title"] == "" {
		return IssueDoc{}, errors.New("issue markdown missing title")
	}
	number, err := strconv.Atoi(fields["number"])
	if err != nil {
		return IssueDoc{}, fmt.Errorf("issue markdown has invalid number %q", fields["number"])
	}
	if fields["status"] == "" {
		fields["status"] = StatusTodo
	}
	if err := validateStatus(fields["status"]); err != nil {
		return IssueDoc{}, err
	}
	priority := 0
	if p := fields["priority"]; p != "" {
		if priority, err = strconv.Atoi(p); err != nil {
			return IssueDoc{}, fmt.Errorf("issue markdown has invalid priority %q", p)
		}
	}
	createdAt, _ := time.Parse(time.RFC3339, fields["created_at"])
	updatedAt, _ := time.Parse(time.RFC3339, fields["updated_at"])
	return IssueDoc{
		ID:          fields["id"],
		Number:      number,
		Title:       fields["title"],
		Status:      fields["status"],
		Assignee:    fields["assignee"],
		Priority:    priority,
		CreatedAt:   createdAt,
		UpdatedAt:   updatedAt,
		Description: body,
	}, nil
}

func formatIssueMarkdown(doc IssueDoc) string {
	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("id: " + doc.ID + "\n")
	b.WriteString("number: " + strconv.Itoa(doc.Number) + "\n")
	b.WriteString("title: " + doc.Title + "\n")
	b.WriteString("status: " + doc.Status + "\n")
	b.WriteString("assignee: " + doc.Assignee + "\n")
	if doc.Priority != 0 {
		b.WriteString("priority: " + strconv.Itoa(doc.Priority) + "\n")
	}
	b.WriteString("created_at: " + doc.CreatedAt.Format(time.RFC3339) + "\n")
	b.WriteString("updated_at: " + doc.UpdatedAt.Format(time.RFC3339) + "\n")
	b.WriteString("---\n")
	b.WriteString(doc.Description)
	if !strings.HasSuffix(doc.Description, "\n") {
		b.WriteString("\n")
	}
	return b.String()
}
