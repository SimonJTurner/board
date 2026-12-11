package board

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"
)

type WatchConfig struct {
	Project     string
	Interval    time.Duration
	HookCmd     string
	HookTimeout time.Duration
	EnableMap   map[string]bool
}

const defaultHookTimeout = 30 * time.Second

func (cfg *WatchConfig) applyDefaults() {
	if cfg.Interval <= 0 {
		cfg.Interval = 2 * time.Second
	}
	if cfg.HookTimeout <= 0 {
		cfg.HookTimeout = defaultHookTimeout
	}
	if cfg.EnableMap == nil {
		cfg.EnableMap = DefaultEnabledEventTypes
	}
}

func Watch(ctx context.Context, store *Store, cfg WatchConfig) error {
	cfg.applyDefaults()

	prev, err := store.LoadBoard(cfg.Project)
	if err != nil {
		return err
	}
	hooks := newHookRunner(cfg.HookCmd, cfg.HookTimeout, func(err error) { log.Print(err) })
	defer hooks.Close()

	ticker := time.NewTicker(cfg.Interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			curr, err := store.LoadBoard(cfg.Project)
			if err != nil {
				log.Printf("watch: failed loading board: %v", err)
				continue
			}
			for _, ev := range diffIssues(prev, curr, cfg.EnableMap) {
				fmt.Println(formatEventLine(ev))
				hooks.Enqueue(ev)
			}
			prev = curr
		}
	}
}

// hookRunner runs the hook command for each event, in order, on a background
// goroutine, so a slow hook never blocks polling or the TUI.
type hookRunner struct {
	cmd     string
	timeout time.Duration
	onError func(error)
	queue   chan Event
	done    chan struct{}
}

func newHookRunner(cmd string, timeout time.Duration, onError func(error)) *hookRunner {
	h := &hookRunner{cmd: cmd, timeout: timeout, onError: onError}
	if cmd == "" {
		return h
	}
	h.queue = make(chan Event, 256)
	h.done = make(chan struct{})
	go func() {
		defer close(h.done)
		for ev := range h.queue {
			if err := h.run(ev); err != nil && h.onError != nil {
				h.onError(err)
			}
		}
	}()
	return h
}

func (h *hookRunner) Enqueue(ev Event) {
	if h.queue == nil {
		return
	}
	select {
	case h.queue <- ev:
	default:
		if h.onError != nil {
			h.onError(fmt.Errorf("watch: hook queue full, dropped %s event for %s", ev.Type, ev.IssueID))
		}
	}
}

// Close waits for queued hooks to finish.
func (h *hookRunner) Close() {
	if h.queue == nil {
		return
	}
	close(h.queue)
	<-h.done
}

func (h *hookRunner) run(ev Event) error {
	b, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("watch: marshal event failed: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), h.timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", h.cmd)
	cmd.Stdin = bytes.NewReader(b)
	isolateHook(cmd)
	// Stop waiting for output pipes shortly after a kill, even if some
	// grandchild escaped the process group and still holds them open.
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		return fmt.Errorf("watch: hook timed out after %s (%s)", h.timeout, h.cmd)
	}
	if err != nil {
		return fmt.Errorf("watch: hook failed (%s): %v; output=%s", h.cmd, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func diffIssues(prev, curr BoardMeta, enabled map[string]bool) []Event {
	prevByID := make(map[string]IssueMeta, len(prev.Issues))
	for _, m := range prev.Issues {
		prevByID[m.ID] = m
	}
	currByID := make(map[string]IssueMeta, len(curr.Issues))
	for _, m := range curr.Issues {
		currByID[m.ID] = m
	}

	now := time.Now().UTC()
	events := make([]Event, 0)
	add := func(ev Event) {
		if enabled[ev.Type] {
			ev.Project = curr.Project
			ev.Timestamp = now
			events = append(events, ev)
		}
	}
	for id, cur := range currByID {
		base := Event{IssueID: cur.ID, Number: cur.Number, Title: cur.Title, Status: cur.Status}
		old, existed := prevByID[id]
		if !existed {
			ev := base
			ev.Type = EventIssueCreated
			ev.Assignee = cur.Assignee
			add(ev)
			continue
		}
		if old.Status != cur.Status {
			ev := base
			ev.Type = EventIssueStatusChanged
			ev.Status = ""
			ev.OldStatus, ev.NewStatus = old.Status, cur.Status
			add(ev)
		}
		if old.Assignee != cur.Assignee {
			ev := base
			ev.Type = EventIssueAssigneeChanged
			ev.OldAssignee, ev.NewAssignee = old.Assignee, cur.Assignee
			add(ev)
		}
		if old.Title != cur.Title {
			ev := base
			ev.Type = EventIssueTitleChanged
			ev.OldTitle, ev.NewTitle = old.Title, cur.Title
			add(ev)
		}
		if old.DescriptionChecksum != cur.DescriptionChecksum {
			ev := base
			ev.Type = EventIssueDescriptionChanged
			add(ev)
		}
		if old.Priority != cur.Priority {
			ev := base
			ev.Type = EventIssuePriorityChanged
			ev.OldPriority, ev.NewPriority = old.Priority, cur.Priority
			add(ev)
		}
	}
	for id, old := range prevByID {
		if _, still := currByID[id]; !still {
			add(Event{Type: EventIssueDeleted, IssueID: old.ID, Number: old.Number, Title: old.Title, Status: old.Status, Assignee: old.Assignee})
		}
	}

	sort.Slice(events, func(i, j int) bool {
		if events[i].Number == events[j].Number {
			return events[i].Type < events[j].Type
		}
		return events[i].Number < events[j].Number
	})
	return events
}

func formatEventLine(ev Event) string {
	actionIcon := actionIconForEvent(ev.Type)
	switch ev.Type {
	case EventIssueStatusChanged:
		return fmt.Sprintf(
			"%s %s #%d %s  %s %s -> %s %s",
			actionIcon,
			ev.Project,
			ev.Number,
			ev.Title,
			statusIcon(ev.OldStatus),
			ev.OldStatus,
			statusIcon(ev.NewStatus),
			ev.NewStatus,
		)
	default:
		return fmt.Sprintf(
			"%s %s #%d %s  %s %s",
			actionIcon,
			ev.Project,
			ev.Number,
			ev.Title,
			statusIcon(ev.Status),
			ev.Status,
		)
	}
}

func actionIconForEvent(eventType string) string {
	switch eventType {
	case EventIssueCreated:
		return "🆕"
	case EventIssueStatusChanged:
		return "🔄"
	case EventIssueAssigneeChanged:
		return "👤"
	case EventIssueTitleChanged:
		return "✏️"
	case EventIssueDescriptionChanged:
		return "📝"
	case EventIssuePriorityChanged:
		return "⏫"
	case EventIssueDeleted:
		return "🗑️"
	default:
		return "ℹ️"
	}
}

func statusIcon(status string) string {
	switch status {
	case StatusTodo:
		return "📌"
	case StatusInProgress:
		return "🚧"
	case StatusDone:
		return "✅"
	case StatusCancelled:
		return "⛔"
	default:
		return "❔"
	}
}

func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return (info.Mode() & os.ModeCharDevice) != 0
}
