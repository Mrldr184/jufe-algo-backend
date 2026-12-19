package app

import "sort"

// RankReportMembers is the period ranking's single tie-break owner:
// solved_pairs desc, ac_submits desc, submits desc, user_id asc; only
// solved_pairs>0 receives a dense 1-based rank.
func RankReportMembers(members []ReportMember) ReportRanking {
	out := append([]ReportMember(nil), members...)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.SolvedPairs != b.SolvedPairs {
			return a.SolvedPairs > b.SolvedPairs
		}
		if a.ACSubmits != b.ACSubmits {
			return a.ACSubmits > b.ACSubmits
		}
		if a.Submits != b.Submits {
			return a.Submits > b.Submits
		}
		return a.UserID < b.UserID
	})
	var rank int64
	for i := range out {
		out[i].Rank = 0
		if out[i].SolvedPairs > 0 {
			rank++
			out[i].Rank = rank
		}
	}
	return ReportRanking{Members: out}
}
