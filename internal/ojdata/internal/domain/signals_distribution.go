package domain

// Distribution helpers (SIGNALS-SPEC §3): strict-less percentiles, medians,
// off-peak histogram distance and unique AC-minute signatures.

import (
	"math"
	"sort"

	"jufe-algo/internal/ojdata/internal/achievement"
)

// percentileOf computes strict-less percentile over eligible users.
func percentileOf(all []Facts, value func(Facts) float64, target float64, minSample int) float64 {
	values := make([]float64, 0, len(all))
	for _, facts := range all {
		values = append(values, value(facts))
	}
	return percentileValue(target, values, minSample)
}

// percentileValue applies achievement.Percentile with strict-less counting.
func percentileValue(target float64, values []float64, minSample int) float64 {
	less := 0
	for _, candidate := range values {
		if candidate < target {
			less++
		}
	}
	percent, ok := achievement.Percentile(less, len(values), minSample)
	if !ok {
		return 0
	}
	return percent
}

// uniqueMaxIndex returns the index of the sole site-wide maximum of one
// distribution fact, or -1 when that maximum is shared or nobody is above zero.
// G#41/#42 read 第一 as unique max: a tie unlocks nobody.
func uniqueMaxIndex(all []Facts, value func(Facts) int) int {
	best, leader, tied := 0, -1, false
	for i, facts := range all {
		candidate := value(facts)
		switch {
		case candidate > best:
			best, leader, tied = candidate, i, false
		case candidate == best && candidate > 0:
			tied = true
		}
	}
	if tied {
		return -1
	}
	return leader
}

// uniqueMinuteSignatures marks users whose AC-minute set is unique site-wide.
func uniqueMinuteSignatures(all []Facts) map[string]bool {
	counts := make(map[string]int, len(all))
	signatures := make(map[string]string, len(all))
	for _, facts := range all {
		signature := joinMinutes(facts.ACMinutes)
		signatures[facts.UserID] = signature
		counts[signature]++
	}
	out := make(map[string]bool, len(all))
	for userID, signature := range signatures {
		out[userID] = counts[signature] == 1 && signature != ""
	}
	return out
}

func joinMinutes(minutes []string) string {
	sorted := append([]string(nil), minutes...)
	sort.Strings(sorted)
	out := ""
	for _, minute := range sorted {
		out += minute + ";"
	}
	return out
}

// offPeakDistances is the L1 distance between a user's 24h histogram and the
// site-wide average distribution (larger = more off-peak).
func offPeakDistances(all []Facts) map[string]float64 {
	var site [24]float64
	for _, facts := range all {
		for hour := 0; hour < 24; hour++ {
			site[hour] += float64(facts.HourHist[hour])
		}
	}
	total := 0.0
	for _, value := range site {
		total += value
	}
	out := make(map[string]float64, len(all))
	for _, facts := range all {
		userTotal := 0.0
		for _, value := range facts.HourHist {
			userTotal += float64(value)
		}
		distance := 0.0
		for hour := 0; hour < 24; hour++ {
			expected := 0.0
			if total > 0 {
				expected = site[hour] / total * userTotal
			}
			distance += math.Abs(float64(facts.HourHist[hour]) - expected)
		}
		out[facts.UserID] = distance
	}
	return out
}

// todayRatePercentile: among users with today submits >= 10, strict-less AC-rate.
func todayRatePercentile(all []Facts, target Facts) float64 {
	if target.TodaySubmit < 10 {
		return 0
	}
	values := make([]float64, 0, len(all))
	for _, facts := range all {
		if facts.TodaySubmit >= 10 {
			values = append(values, facts.Signals.AcRate)
		}
	}
	return percentileValue(target.Signals.AcRate, values, 101)
}
