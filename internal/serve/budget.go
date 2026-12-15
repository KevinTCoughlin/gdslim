package serve

import (
	"fmt"
	"sync"
	"time"
)

// TemplateBudget caps how many distinct templates the server builds for
// jobs in a sliding window. Every new build profile a job brings costs a
// template build outside the job's sandbox and its limits (about 5 GB of
// memory at the link, and many minutes of every CPU), so without a cap,
// anyone who can submit jobs can keep the machine building. A template
// built within the window, such as one whose build failed, costs nothing
// more to build again.
type TemplateBudget struct {
	// Max is the most distinct templates built in Window; 0 builds none
	// (jobs then need templates the cache has).
	Max int
	// Window is how far back builds count; 0 means an hour.
	Window time.Duration

	mu    sync.Mutex
	built map[string]time.Time
	now   func() time.Time
}

// errBudget says a job's template is refused for the budget.
type errBudget struct {
	max    int
	window time.Duration
	next   time.Time
}

func (e errBudget) Error() string {
	if e.max == 0 {
		return "this server builds no templates for jobs (-template-builds 0), and the cache lacks the one this job's project needs"
	}
	window := e.window.String()
	if e.window == time.Hour {
		window = "hour"
	}
	return fmt.Sprintf("the server has built %d new templates in the past %s, its limit (-template-builds), and this job's project needs another: try again after %s, when the oldest of them no longer counts",
		e.max, window, e.next.UTC().Format("15:04 UTC"))
}

// Take reserves a build of the template key, the request's identity: it
// reports nil if that template was built within the window, or the budget
// has room, and otherwise an error that says when it will.
func (b *TemplateBudget) Take(key string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	if b.now != nil {
		now = b.now()
	}
	window := b.Window
	if window <= 0 {
		window = time.Hour
	}
	if b.built == nil {
		b.built = map[string]time.Time{}
	}
	var oldest time.Time
	for k, at := range b.built {
		if now.Sub(at) >= window {
			delete(b.built, k)
		} else if oldest.IsZero() || at.Before(oldest) {
			oldest = at
		}
	}
	if _, ok := b.built[key]; ok {
		return nil
	}
	if len(b.built) >= b.Max {
		return errBudget{max: b.Max, window: window, next: oldest.Add(window)}
	}
	b.built[key] = now
	return nil
}
