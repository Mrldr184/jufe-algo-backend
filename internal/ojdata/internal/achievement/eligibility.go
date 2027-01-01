package achievement

// Eligibility and percentile helpers shared with the ranking口径 (《成就规则目录》, 《统计怎么算》).

import "jufe-algo/internal/platform/authz"

// User is the minimal eligibility projection (IAM columns).
type User struct {
	Role    string
	Status  string
	IsTest  bool
	Deleted bool
}

// Eligible reports whether a user participates in site-wide distributions.
//
// Same rule as ranking (R4/R5/R19): ACTIVE, not deleted, not a teacher (role
// TEACHER), not a test account. ADMIN/ASSISTANT/STUDENT are all eligible.
func Eligible(user User) bool {
	if user.Deleted || user.IsTest || user.Status != "ACTIVE" {
		return false
	}
	return user.Role != string(authz.RoleTeacher)
}

// minSamples are the appendix 《成就规则目录》 minimum sample sizes for percentile badges.
const (
	MinSampleNight    = 11  // night >= 90 needs >= 11
	MinSampleOffPeak  = 21  // off-peak >= 95 needs >= 21
	MinSampleTodayTop = 101 // today >= 99 needs >= 101
)

// Percentile returns the strict-less percentile (0..100) for one user value.
//
// percentile = count(value' strictly less than value) / total * 100. Ties are
// never counted as "less", which is why 100% requires every other eligible user
// to be strictly below — the old (n-1)/n shortcut is deliberately not used.
// ok=false when total < minSample: the badge must not be produced at all.
func Percentile(lessCount, total, minSample int) (float64, bool) {
	if total <= 0 || total < minSample || lessCount < 0 {
		return 0, false
	}
	if lessCount >= total {
		lessCount = total - 1 // a user is never strictly less than itself
	}
	return float64(lessCount) * 100 / float64(total), true
}

// Median returns the site median for a sorted sample (even count: mean of middles).
func Median(sorted []float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	mid := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[mid]
	}
	return (sorted[mid-1] + sorted[mid]) / 2
}
