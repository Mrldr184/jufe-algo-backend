package app

import "sort"

// rankedMemberRow carries the current aggregate and its independently computed comparison rank.
type rankedMemberRow struct {
	Member   OJDReportMember
	Rank     int64
	PrevRank int64
}

func rankedMemberRows(cur, prev []OJDReportMember) []rankedMemberRow {
	prevRanks := make(map[string]int64, len(prev))
	for _, m := range prev {
		prevRanks[m.UserID] = m.Rank
	}
	rows := make([]rankedMemberRow, 0, len(cur))
	for _, m := range cur {
		rows = append(rows, rankedMemberRow{Member: m, Rank: m.Rank, PrevRank: prevRanks[m.UserID]})
	}
	return rows
}

// movementRows returns rising members first (delta desc, rank, id), then newcomers by rank/id.
func movementRows(cur, prev []OJDReportMember) []rankedMemberRow {
	rows := rankedMemberRows(cur, prev)
	rising := make([]rankedMemberRow, 0)
	newcomers := make([]rankedMemberRow, 0)
	for _, row := range rows {
		if row.Rank == 0 {
			continue
		}
		if row.PrevRank == 0 {
			newcomers = append(newcomers, row)
			continue
		}
		if row.PrevRank > row.Rank {
			rising = append(rising, row)
		}
	}
	sort.SliceStable(rising, func(i, j int) bool {
		di, dj := rising[i].PrevRank-rising[i].Rank, rising[j].PrevRank-rising[j].Rank
		if di != dj {
			return di > dj
		}
		if rising[i].Rank != rising[j].Rank {
			return rising[i].Rank < rising[j].Rank
		}
		return rising[i].Member.UserID < rising[j].Member.UserID
	})
	sort.SliceStable(newcomers, func(i, j int) bool {
		if newcomers[i].Rank != newcomers[j].Rank {
			return newcomers[i].Rank < newcomers[j].Rank
		}
		return newcomers[i].Member.UserID < newcomers[j].Member.UserID
	})
	out := append([]rankedMemberRow(nil), rising...)
	for _, row := range newcomers {
		if len(out) == 10 {
			break
		}
		out = append(out, row)
	}
	if len(out) > 10 {
		out = out[:10]
	}
	return out
}
