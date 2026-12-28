package sloghook

import (
	"context"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/uptrace/bun"
)

// ctxKeyTracker is the context key under which WithStatementTracker stores the
// request's StatementTracker.
type ctxKeyTracker struct{}

// StatementTracker knows which SQL statements of one request are running, so
// that a request that runs out of time can say what it was waiting for. It is
// safe for concurrent use: a request may run several queries at once.
//
// "Running" starts before database/sql takes a connection from the pool, so it
// includes the wait for one. The pool's own counters tell the two apart: with
// every connection in use, the statement may never have reached the database.
// It ends when bun gets its result: rows a caller iterates itself are not
// covered.
//
// Everything is measured as of the deadline of the context the tracker was made
// for. That deadline is also what interrupts the statements, so by the time
// anybody looks they are often over: one that ends after the deadline still
// counts as running, and one that starts after it is ignored.
type StatementTracker struct {
	deadline time.Time // zero: no deadline

	mu      sync.Mutex
	running map[*bun.QueryEvent]*statement
	done    int
}

// statement is what the tracker copies from a bun.QueryEvent when it starts: the
// event itself must not be read later, bun writes to it from the goroutine of
// the query.
type statement struct {
	operation string
	table     string
	rawSQL    string // SQL written by hand, to derive the two above from
	startedAt time.Time
}

// StatementSnapshot is the state of a StatementTracker. Operation, Table and
// Elapsed describe the oldest running statement, and are zero without one.
// It never carries the SQL text, which has the arguments inlined.
type StatementSnapshot struct {
	Running   int
	Done      int
	Operation string
	Table     string // empty when it could not be told
	Elapsed   time.Duration
}

// WithStatementTracker returns a context whose statements are tracked by the
// returned tracker, up to the deadline of ctx if it has one.
func WithStatementTracker(ctx context.Context) (context.Context, *StatementTracker) {
	deadline, _ := ctx.Deadline()
	tracker := &StatementTracker{deadline: deadline, running: make(map[*bun.QueryEvent]*statement)}

	return context.WithValue(ctx, ctxKeyTracker{}, tracker), tracker
}

// trackerFromContext returns the tracker of the request, or nil outside of one.
func trackerFromContext(ctx context.Context) *StatementTracker {
	tracker, _ := ctx.Value(ctxKeyTracker{}).(*StatementTracker)

	return tracker
}

// expired reports whether the deadline has passed at the given time.
func (t *StatementTracker) expired(at time.Time) bool {
	return !t.deadline.IsZero() && !at.Before(t.deadline)
}

// begin registers a statement. A nil tracker does nothing.
func (t *StatementTracker) begin(event *bun.QueryEvent) {
	if t == nil || t.expired(event.StartTime) {
		return
	}

	stmt := &statement{startedAt: event.StartTime}

	switch query := event.IQuery.(type) {
	case nil, *bun.RawQuery:
		// bun knows no table here, and calls every RawQuery a SELECT.
		stmt.rawSQL = event.Query
	default:
		stmt.operation = query.Operation()
		stmt.table = tableName(query.GetTableName())
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	t.running[event] = stmt
}

// end marks a statement as done, unless the deadline came first. A nil tracker
// does nothing.
func (t *StatementTracker) end(event *bun.QueryEvent) {
	if t == nil {
		return
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	if _, ok := t.running[event]; !ok || t.expired(time.Now()) {
		return
	}

	delete(t.running, event)
	t.done++
}

// Snapshot returns the current state, or the state at the deadline once it has
// passed.
func (t *StatementTracker) Snapshot() StatementSnapshot {
	oldest, snapshot := t.oldest()
	if snapshot.Running == 0 {
		return snapshot
	}

	at := time.Now()
	if t.expired(at) {
		at = t.deadline
	}

	snapshot.Elapsed = at.Sub(oldest.startedAt)
	snapshot.Operation, snapshot.Table = oldest.operation, oldest.table

	if oldest.rawSQL != "" {
		snapshot.Operation, snapshot.Table = describeRawSQL(oldest.rawSQL)
	}

	return snapshot
}

// oldest returns the running statement that started first, nil without one, and the counters.
func (t *StatementTracker) oldest() (*statement, StatementSnapshot) {
	t.mu.Lock()
	defer t.mu.Unlock()

	var oldest *statement

	for _, stmt := range t.running {
		if oldest == nil || stmt.startedAt.Before(oldest.startedAt) {
			oldest = stmt
		}
	}

	return oldest, StatementSnapshot{Running: len(t.running), Done: t.done}
}

var (
	// reTableName matches a table name with an optional alias. bun also returns
	// short table expressions, whose arguments are inlined: those don't match.
	reTableName = regexp.MustCompile(`^\s*"?([A-Za-z_][\w.]*)"?(?:\s+(?:(?i:AS)\s+)?"?[A-Za-z_]\w*"?)?\s*$`)

	reRawOperation = regexp.MustCompile(`^\s*([A-Za-z]+)`)
	reRawTable     = regexp.MustCompile(`(?i)\b(?:FROM|INTO|UPDATE)\s+"?([A-Za-z_][\w.]*)`)
)

// tableName reduces a table expression to the name of the table, or to nothing
// when it is anything more than a name and an alias.
func tableName(expr string) string {
	return firstGroup(reTableName, expr)
}

// describeRawSQL finds the operation and the first table of a hand-written
// statement. String literals are dropped first, so that no argument is ever
// taken for a name.
func describeRawSQL(query string) (string, string) {
	operation := strings.ToUpper(firstGroup(reRawOperation, query))
	table := firstGroup(reRawTable, reStringLiteral.ReplaceAllString(query, "?"))

	return operation, table
}

func firstGroup(re *regexp.Regexp, text string) string {
	match := re.FindStringSubmatch(text)
	if match == nil {
		return ""
	}

	return match[1]
}
