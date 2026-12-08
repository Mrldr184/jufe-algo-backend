package domain

// Progress is one member's completion state on one task (08 §2.11 #2).
type Progress struct {
	UserID     string
	TotalItems int
	DoneItems  int
	Completed  bool
	// Done/Source are keyed by item id; item metadata lives in Task.Items.
	Done   map[string]bool
	Source map[string]string
}

// ItemAggregate is one item's cross-member completion counts.
type ItemAggregate struct {
	ItemID  string
	Done    int
	Checked int
}

// Totals is the whole-task completion: Done/Total are member×item slots.
type Totals struct {
	Done    int `json:"done"`
	Total   int `json:"total"`
	Percent int `json:"percent"`
}

// Percent rounds done/total to 0..100 (half-up; 0 when total is empty).
func Percent(done, total int) int {
	if total <= 0 {
		return 0
	}
	return (done*100 + total/2) / total
}

// Judgement is the immutable result of one Judge call (single entry, no cache).
type Judgement struct {
	Members []Progress
	Items   []ItemAggregate
	Totals  Totals
}

// ProgressOf returns one member's progress; ok=false when the user is not a member.
func (j Judgement) ProgressOf(userID string) (Progress, bool) {
	for i := range j.Members {
		if j.Members[i].UserID == userID {
			return j.Members[i], true
		}
	}
	return Progress{UserID: userID}, false
}

// Completed reports whether the member finished every item.
func (j Judgement) Completed(userID string) bool {
	progress, ok := j.ProgressOf(userID)
	return ok && progress.Completed
}

// ProblemRef is the lookup key shared with the OJD solved-keys port.
func ProblemRef(platform, key string) string { return platform + "\x00" + key }

// Aggregate is the only completion rule (R-W4-1): manual checks override the
// automatic result; PROBLEM counts career AC (including before the start),
// COUNT counts distinct window AC >= target, MANUAL never auto-completes.
//
// Inputs are pre-fetched facts so this stays a pure function:
//   - solved[userID][ProblemRef] is the career-AC lookup;
//   - windowAC[userID] is distinct AC count in [start_at, due_at).
func Aggregate(items []Item, members []Member, checks []Check, solved map[string]map[string]bool, windowAC map[string]int) Judgement {
	checked := checkedIndex(checks)
	judgement := Judgement{
		Members: make([]Progress, 0, len(members)),
		Items:   make([]ItemAggregate, 0, len(items)),
	}
	doneByItem := make(map[string]int, len(items))
	checkedByItem := make(map[string]int, len(items))
	for _, member := range members {
		progress := progressOf(member, items, checked, solved, windowAC)
		for _, item := range items {
			if progress.Done[item.ID] {
				doneByItem[item.ID]++
			}
			if checked[member.UserID][item.ID] {
				checkedByItem[item.ID]++
			}
		}
		judgement.Members = append(judgement.Members, progress)
	}
	for _, item := range items {
		judgement.Items = append(judgement.Items, ItemAggregate{
			ItemID: item.ID, Done: doneByItem[item.ID], Checked: checkedByItem[item.ID],
		})
	}
	judgement.Totals = totalsOf(judgement.Members, len(items))
	return judgement
}

func checkedIndex(checks []Check) map[string]map[string]bool {
	out := make(map[string]map[string]bool, len(checks))
	for _, check := range checks {
		if out[check.UserID] == nil {
			out[check.UserID] = make(map[string]bool)
		}
		out[check.UserID][check.ItemID] = true
	}
	return out
}

func progressOf(member Member, items []Item, checked map[string]map[string]bool, solved map[string]map[string]bool, windowAC map[string]int) Progress {
	progress := Progress{
		UserID: member.UserID, TotalItems: len(items),
		Done: make(map[string]bool, len(items)), Source: make(map[string]string, len(items)),
	}
	for _, item := range items {
		source := itemSource(item, member.UserID, checked, solved, windowAC)
		if source == SourceNone {
			continue
		}
		progress.Done[item.ID] = true
		progress.Source[item.ID] = source
		progress.DoneItems++
	}
	progress.Completed = len(items) > 0 && progress.DoneItems == len(items)
	return progress
}

func itemSource(item Item, userID string, checked map[string]map[string]bool, solved map[string]map[string]bool, windowAC map[string]int) string {
	if checked[userID][item.ID] {
		return SourceManual
	}
	switch {
	case item.Type == ItemTypeProblem && solved[userID][ProblemRef(item.Platform, item.ProblemKey)]:
		return SourceAuto
	case item.IsCount() && windowAC[userID] >= item.TargetCount:
		return SourceAuto
	default:
		return SourceNone
	}
}

func totalsOf(progresses []Progress, itemCount int) Totals {
	totals := Totals{Total: len(progresses) * itemCount}
	for i := range progresses {
		totals.Done += progresses[i].DoneItems
	}
	// Percent is rounded half-up so 1/3 -> 33 and 2/3 -> 67.
	totals.Percent = Percent(totals.Done, totals.Total)
	return totals
}
