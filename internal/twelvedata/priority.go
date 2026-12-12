package twelvedata

import "context"

// Priority says whether someone is waiting on a call. Interactive calls may
// spend the whole minute's budget; background calls leave a reserve for them,
// so a scheduled refresh of thousands of symbols never delays a backtest.
type Priority int

// Priorities, highest first.
const (
	// Interactive: a trader or an API client is waiting (backtests, stream
	// warm-up). The default for a context without a priority.
	Interactive Priority = iota
	// Background: scheduled work nobody is waiting on (daily rule passes,
	// news polls).
	Background
)

// String names p for logs and metric labels.
func (p Priority) String() string {
	if p == Background {
		return "background"
	}
	return "interactive"
}

type priorityKey struct{}

// WithPriority marks every call made with ctx as p.
func WithPriority(ctx context.Context, p Priority) context.Context {
	return context.WithValue(ctx, priorityKey{}, p)
}

func priorityOf(ctx context.Context) Priority {
	if p, ok := ctx.Value(priorityKey{}).(Priority); ok {
		return p
	}
	return Interactive
}
