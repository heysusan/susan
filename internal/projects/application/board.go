package application

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gplanchat/susan/internal/projects/domain"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

// Column is a column of the kanban board.
type Column string

const (
	ColumnIdea           Column = "idea"
	ColumnDesign         Column = "design"
	ColumnReady          Column = "ready"
	ColumnInProgress     Column = "in-progress"
	ColumnAwaitingAnswer Column = "awaiting-answer"
	ColumnInReview       Column = "in-review"
	ColumnDone           Column = "done"
)

// Columns lists the columns in the order of the board.
var Columns = []Column{ColumnIdea, ColumnDesign, ColumnReady, ColumnInProgress, ColumnAwaitingAnswer, ColumnInReview, ColumnDone}

// LastRunKind tells what the dashboard knows of the last run of an item: none was started, the runs list it, or they do not
// (yet). The page adds a fourth kind, a run it launched itself and the list does not hold yet; the server has no such kind.
type LastRunKind string

const (
	LastRunNone     LastRunKind = "none"
	LastRunListed   LastRunKind = "listed"
	LastRunNotFound LastRunKind = "not-found"
)

// LastRun is the last run of an item. Status is the status of a listed run, as the runs context writes it. Cause says why
// a listed run failed or was lost, nil when the run did not fail or the runs context knows nothing of why.
type LastRun struct {
	Kind   LastRunKind
	ID     domain.RunID
	Status string
	Cause  *RunCause
	// Progress is where an active run stands, nil for a run that is not active.
	Progress *RunProgress
}

// RunProgress is where an active run stands: its workflow, the step it runs (empty when none runs yet), how many steps
// ended, how many the workflow has (0 when the dashboard does not hold its definition), and when it started.
type RunProgress struct {
	Workflow, CurrentStep string
	StepsDone, StepsTotal int
	StartedAt             time.Time
}

// RunCause is why the last run of a card failed: the step that failed (empty when the run failed outside awf), the reason
// code of a failure outside awf (WorkspaceCloneFailed, BranchPushRejected...; empty otherwise), and a one-line summary of
// at most MaxCauseRunes runes, never a stack trace (empty when the source gives no output).
type RunCause struct {
	Step, Reason, Summary string
}

// MaxCauseRunes is the most runes the summary of a RunCause holds, its « … » included.
const MaxCauseRunes = 200

// Active says whether the run is listed pending or running. A run the dashboard does not list counts as not active.
func (r LastRun) Active() bool {
	return r.Kind == LastRunListed && (r.Status == "pending" || r.Status == "running")
}

// Failed says whether the run is listed failed or lost.
func (r LastRun) Failed() bool {
	return r.Kind == LastRunListed && (r.Status == "failed" || r.Status == "lost")
}

// ColumnOf places a card from its status, the progress of its change, how many runs it had and its last run. It is the rule
// of columnOf in dashboard/src/domain/board.ts; testdata/board-columns.json of the domain holds the cases both check.
func ColumnOf(status domain.Status, progress *ChangeProgress, runs int, last LastRun) Column {
	if status == domain.Ready {
		if last.Active() {
			return ColumnInProgress
		}
		return ColumnReady
	}
	if status != domain.Backlog {
		return Column(status)
	}
	designed := last.Active()
	if p := progress; !designed && p != nil {
		if p.Known {
			designed = p.DraftingBranch || p.Accepted != PlaceNone || p.Archived != PlaceNone || p.Tasks != nil
		} else {
			designed = runs > 0
		}
	}
	if designed {
		return ColumnDesign
	}
	return ColumnIdea
}

// RunFact is what the runs context knows of a run: its status (pending, running, completed, failed, cancelled, lost or
// unknown), when it started, and when it finished (zero while it runs). FailedStep and FailedOutput are the first failed
// step and the end of its output, when the source gives them; FailureReason and FailureMessage say why the run failed
// outside awf (the clone of its repository, the push of its branch). Each is empty when the source does not say.
// Workflow is the workflow of the run; CurrentStep the step it runs (empty when none), StepsDone the steps that ended and
// StepsTotal the steps of its definition (0 when the dashboard does not hold it).
type RunFact struct {
	Status         string
	StartedAt      time.Time
	FinishedAt     time.Time
	Workflow       string
	CurrentStep    string
	StepsDone      int
	StepsTotal     int
	FailedStep     string
	FailedOutput   string
	FailureReason  string
	FailureMessage string
}

// causeOf is the cause of a failed or lost run, nil when the fact says nothing of it.
func causeOf(f RunFact) *RunCause {
	c := RunCause{Step: f.FailedStep, Reason: f.FailureReason}
	if f.FailureMessage != "" {
		c.Summary = summaryLine(f.FailureMessage, false)
	} else {
		c.Summary = summaryLine(f.FailedOutput, true)
	}
	if c == (RunCause{}) {
		return nil
	}
	return &c
}

var (
	ansiEscape = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)
	// goFrame is a line of a Go stack trace that names a function: main.main(), runtime.gopanic({0x1, 0x2}).
	goFrame = regexp.MustCompile(`^\S+\(.*\)$`)
)

// summaryLine keeps one line of a text, without its colour codes and control characters, cut at MaxCauseRunes runes:
// the first line of a message, or the last line of an output that is not a frame of a stack trace.
func summaryLine(text string, last bool) string {
	lines := strings.Split(ansiEscape.ReplaceAllString(text, ""), "\n")
	if last {
		slices.Reverse(lines)
	}
	for _, line := range lines {
		line = strings.TrimRight(strings.Map(func(r rune) rune {
			if unicode.IsControl(r) && r != '\t' {
				return -1
			}
			return r
		}, line), " \t")
		if strings.TrimSpace(line) == "" || (last && isTraceLine(line)) {
			continue
		}
		line = strings.TrimSpace(line)
		if utf8.RuneCountInString(line) > MaxCauseRunes {
			line = string([]rune(line)[:MaxCauseRunes-1]) + "…"
		}
		return line
	}
	return ""
}

// isTraceLine says whether a line of an output belongs to a stack trace rather than to the error it reports.
func isTraceLine(line string) bool {
	if line[0] == ' ' || line[0] == '\t' {
		return true
	}
	for _, prefix := range []string{"goroutine ", "Traceback (", "exit status "} {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return goFrame.MatchString(line)
}

// RunStatuses is the driven port that reads a run as the dashboard lists it. found is false for a run it does not list.
type RunStatuses interface {
	Run(ctx context.Context, run domain.RunID) (fact RunFact, found bool, err error)
}

// DefaultPerColumn is how many cards a column of the board holds when the query does not say.
const DefaultPerColumn = 20

// BoardQuery selects the cards of the board. The board holds the open Task items only: the type and closure of Filter are
// ignored. PerColumn 0 takes DefaultPerColumn.
type BoardQuery struct {
	Filter    ItemFilter
	PerColumn int
}

// BoardCard is a card: its item and its last run.
type BoardCard struct {
	View    ItemView
	LastRun *LastRun // nil when no run was started
}

// BoardColumn is a column: how many cards it has under the filters, and the first of them.
type BoardColumn struct {
	ID    Column
	Total int
	Cards []BoardCard
}

// ClientCount is how many cards a client has.
type ClientCount struct {
	Client string
	Cards  int
}

// Board is every column, in the order of the board, and the cards of each client under every filter but the clients.
type Board struct {
	Columns []BoardColumn
	Clients []ClientCount
}

// placed is a card with its column, before the cut of its column.
type placed struct {
	card   BoardCard
	column Column
}

// Board places the open Task items in the columns and keeps the first PerColumn cards of each: priority P0 to P3, then the
// due date of the milestone (earliest first, none last), then the title in French order, then the id.
func (s *Service) Board(ctx context.Context, q BoardQuery) (Board, error) {
	perColumn := q.PerColumn
	if perColumn <= 0 {
		perColumn = DefaultPerColumn
	}
	f := q.Filter
	f.Type, f.IncludeClosed = domain.Task, false
	clients := f.Clients
	f.Clients = nil
	views, err := s.matching(ctx, f)
	if err != nil {
		return Board{}, err
	}
	counts := countClients(views)
	if len(clients) > 0 {
		views = slices.DeleteFunc(views, func(v ItemView) bool { return !containsFold(clients, v.Client) })
	}
	// The column of a backlog card depends on the progress of its change: read it for those cards first.
	s.readProgressesWhere(ctx, views, func(v ItemView) bool { return v.Status == domain.Backlog })
	cards := make([]placed, 0, len(views))
	for _, v := range views {
		last, err := s.lastRunOf(ctx, v)
		if err != nil {
			return Board{}, err
		}
		card := BoardCard{View: v}
		if last.Kind != LastRunNone {
			card.LastRun = &last
		}
		cards = append(cards, placed{card: card, column: ColumnOf(v.Status, v.Progress, len(v.Runs), last)})
	}
	order := boardOrder()
	slices.SortStableFunc(cards, func(a, b placed) int { return order(a.card.View, b.card.View) })
	out := Board{Columns: make([]BoardColumn, 0, len(Columns)), Clients: counts}
	for _, id := range Columns {
		col := BoardColumn{ID: id, Cards: []BoardCard{}}
		for _, c := range cards {
			if c.column != id {
				continue
			}
			col.Total++
			if len(col.Cards) < perColumn {
				col.Cards = append(col.Cards, c.card)
			}
		}
		out.Columns = append(out.Columns, col)
	}
	s.readCardProgresses(ctx, out.Columns)
	return out, nil
}

// readCardProgresses reads the progress of the cards kept that do not have it yet: the cards past the backlog.
func (s *Service) readCardProgresses(ctx context.Context, columns []BoardColumn) {
	var views []ItemView
	for _, c := range columns {
		for _, card := range c.Cards {
			views = append(views, card.View)
		}
	}
	s.readProgressesWhere(ctx, views, func(v ItemView) bool { return v.Progress == nil })
	k := 0
	for i := range columns {
		for j := range columns[i].Cards {
			columns[i].Cards[j].View.Progress = views[k].Progress
			k++
		}
	}
}

// readProgressesWhere reads the progress of the views that need it, in place, without dropping anything from the reader.
func (s *Service) readProgressesWhere(ctx context.Context, views []ItemView, need func(ItemView) bool) {
	var idx []int
	var subset []ItemView
	for i, v := range views {
		if need(v) {
			idx = append(idx, i)
			subset = append(subset, v)
		}
	}
	s.readProgresses(ctx, subset, false)
	for k, i := range idx {
		views[i].Progress = subset[k].Progress
	}
}

// lastRunOf reads the last run linked to an item. Without RunFacts, every run counts as not listed.
func (s *Service) lastRunOf(ctx context.Context, v ItemView) (LastRun, error) {
	if len(v.Runs) == 0 {
		return LastRun{Kind: LastRunNone}, nil
	}
	id := v.Runs[len(v.Runs)-1]
	if s.RunFacts == nil {
		return LastRun{Kind: LastRunNotFound, ID: id}, nil
	}
	fact, found, err := s.RunFacts.Run(ctx, id)
	if err != nil {
		return LastRun{}, &StorageError{Op: "read the last run of an item", Err: err}
	}
	if !found {
		return LastRun{Kind: LastRunNotFound, ID: id}, nil
	}
	last := LastRun{Kind: LastRunListed, ID: id, Status: fact.Status}
	if last.Failed() {
		last.Cause = causeOf(fact)
	}
	if last.Active() {
		last.Progress = &RunProgress{
			Workflow: fact.Workflow, CurrentStep: fact.CurrentStep, StepsDone: fact.StepsDone, StepsTotal: fact.StepsTotal, StartedAt: fact.StartedAt,
		}
	}
	return last, nil
}

// countClients counts the views of each client, without case, under the spelling met first in id order; sorted by name
// without case. Views without client are not counted.
func countClients(views []ItemView) []ClientCount {
	sorted := slices.Clone(views)
	slices.SortFunc(sorted, func(a, b ItemView) int { return cmp.Compare(a.Item.ID(), b.Item.ID()) })
	index := map[string]int{}
	out := []ClientCount{}
	for _, v := range sorted {
		if v.Client == "" {
			continue
		}
		key := strings.ToLower(v.Client)
		k, ok := index[key]
		if !ok {
			k = len(out)
			index[key] = k
			out = append(out, ClientCount{Client: v.Client})
		}
		out[k].Cards++
	}
	slices.SortFunc(out, func(a, b ClientCount) int { return cmp.Compare(strings.ToLower(a.Client), strings.ToLower(b.Client)) })
	return out
}

// boardOrder compares two cards: priority, then due date of the milestone (none, or one without due date, last), then title
// in French order, then id. A collator is not safe for concurrent use: each board gets its own.
func boardOrder() func(a, b ItemView) int {
	french := collate.New(language.French)
	due := func(v ItemView) time.Time {
		if v.Milestone == nil {
			return time.Time{}
		}
		return v.Milestone.DueOn
	}
	return func(a, b ItemView) int {
		if c := cmp.Compare(a.Item.Priority(), b.Item.Priority()); c != 0 {
			return c
		}
		da, db := due(a), due(b)
		switch {
		case da.IsZero() != db.IsZero():
			if da.IsZero() {
				return 1
			}
			return -1
		case !da.Equal(db):
			return da.Compare(db)
		}
		return cmp.Or(french.CompareString(a.Item.Title(), b.Item.Title()), cmp.Compare(a.Item.ID(), b.Item.ID()))
	}
}
