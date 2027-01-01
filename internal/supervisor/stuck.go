package supervisor

import "time"

// StuckAfter is how long a title may go without a release before it needs the user.
const StuckAfter = 48 * time.Hour

// Stuck reports whether a title has gone without a release for so long that it needs the user.
func (t TitleStatus) Stuck(now time.Time) bool {
	return t.CanSearch() && t.Reason != "" && now.Sub(t.Since) >= StuckAfter
}
