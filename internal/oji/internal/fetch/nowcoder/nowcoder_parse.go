package nowcoder

// HTML parsing for the NowCoder practice-submission page.
//
// The page is regular HTML, so it is parsed into a tree (golang.org/x/net/html,
// already in go.mod) instead of regexp matching: cell boundaries, nested <a>
// tags and malformed markup are handled the same way a browser would. Every
// unexpected shape fails the fetch: a partial parse would be indistinguishable
// from "fewer submissions" and could advance the checkpoint past unread rows.

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"

	"jufe-algo/internal/oji/internal/fetch"
	"jufe-algo/internal/ojkit"
)

const (
	// practiceTableClass is the class of the submission table (legacy selector
	// "table.table-hover tbody tr").
	practiceTableClass = "table-hover"
	// expectedCells is the legacy-observed column count of the practice page
	// (the legacy fetcher read these nine cells; 《数据从哪里来》 only states that
	// NowCoder has no public JSON).
	expectedCells = 9
	// submitTimeLayout is the Asia/Shanghai wall-clock format of a row.
	submitTimeLayout = "2006-01-02 15:04:05"
	// problemLinkMarker prefixes the canonical practice-problem page.
	problemLinkMarker = "/acm/problem/"
	// shanghaiOffsetSeconds is China Standard Time; the country has had no DST
	// since 1991, so a fixed offset is exact and needs no global location cache.
	shanghaiOffsetSeconds = 8 * 60 * 60
)

// profileRow is one parsed submission row.
type profileRow struct {
	ID          int64
	ProblemKey  string
	ProblemName string
	Verdict     string
	Language    string
	SubmittedAt time.Time
}

// parseProfilePage parses one practice page. A page of a valid profile with no
// submissions yields (nil, nil); a page without the profile markers is an error,
// because that is how a login/permission page looks.
func parseProfilePage(body []byte) ([]profileRow, error) {
	root, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, fetch.NewFailure(fetch.FailureParse, platformName, err)
	}
	table := findPracticeTable(root)
	if table == nil {
		if hasProfileMarker(root) {
			return nil, nil
		}
		// A page without the profile markers is a login/permission page: the binding
		// needs a re-authorization, not a retry storm.
		return nil, fetch.NewFailure(fetch.FailureForbidden, platformName, nil)
	}
	rows := make([]profileRow, 0, 16)
	seen := make(map[int64]struct{})
	for index, tr := range tableRowNodes(table) {
		cells := cellNodes(tr)
		if len(cells) == 0 {
			continue // header row (<th>) or spacing row
		}
		row, err := parseRow(cells)
		if err != nil {
			return nil, fetch.NewFailure(fetch.FailureParse, platformName,
				fmt.Errorf("row %d: %w", index+1, err))
		}
		if _, duplicate := seen[row.ID]; duplicate {
			continue
		}
		seen[row.ID] = struct{}{}
		rows = append(rows, row)
	}
	return rows, nil
}

// findPracticeTable returns the first table with the submission-table class.
func findPracticeTable(root *html.Node) *html.Node {
	var found *html.Node
	walkNodes(root, func(node *html.Node) {
		if found == nil && isElement(node, "table") && hasClass(node, practiceTableClass) {
			found = node
		}
	})
	return found
}

// tableRowNodes returns every <tr> below the table (tbody is optional in HTML).
func tableRowNodes(table *html.Node) []*html.Node {
	rows := make([]*html.Node, 0, 16)
	walkNodes(table, func(node *html.Node) {
		if isElement(node, "tr") {
			rows = append(rows, node)
		}
	})
	return rows
}

// cellNodes returns the direct <td> children of a row.
func cellNodes(tr *html.Node) []*html.Node {
	cells := make([]*html.Node, 0, expectedCells)
	for child := tr.FirstChild; child != nil; child = child.NextSibling {
		if isElement(child, "td") {
			cells = append(cells, child)
		}
	}
	return cells
}

// parseRow maps one nine-cell row; trailing extra cells are tolerated because the
// first nine are the documented layout.
func parseRow(cells []*html.Node) (profileRow, error) {
	if len(cells) < expectedCells {
		return profileRow{}, fmt.Errorf("expected %d cells, got %d", expectedCells, len(cells))
	}
	id, err := parseRunID(normalizedText(cells[0]))
	if err != nil {
		return profileRow{}, err
	}
	key, name, err := problemCell(cells[1])
	if err != nil {
		return profileRow{}, err
	}
	verdict := normalizedText(cells[2])
	if verdict == "" {
		return profileRow{}, errors.New("empty verdict cell")
	}
	submittedAt, err := parseSubmitTime(normalizedText(cells[8]))
	if err != nil {
		return profileRow{}, err
	}
	return profileRow{
		ID:          id,
		ProblemKey:  key,
		ProblemName: name,
		Verdict:     verdict,
		Language:    normalizedText(cells[7]),
		SubmittedAt: submittedAt,
	}, nil
}

// parseRunID validates the first cell (the platform submission id).
func parseRunID(raw string) (int64, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("invalid run id %q", raw)
	}
	return id, nil
}

// problemCell extracts the canonical problem key and display name from the
// problem cell's first /acm/problem/{id} link.
func problemCell(cell *html.Node) (string, string, error) {
	anchor := firstAnchor(cell)
	if anchor == nil {
		return "", "", errors.New("problem cell has no link")
	}
	href := attrValue(anchor, "href")
	problemID, ok := problemIDFromHref(href)
	if !ok || len(problemID) > 20 || !isDigits(problemID) {
		return "", "", fmt.Errorf("unrecognized problem link %q", href)
	}
	key, ok := ojkit.CanonicalKey(ojkit.NowCoder, problemID)
	if !ok {
		return "", "", fmt.Errorf("invalid problem id %q", problemID)
	}
	name := normalizedText(anchor)
	if name == "" {
		name = normalizedText(cell)
	}
	if name == "" {
		name = problemID
	}
	return key, name, nil
}

// problemIDFromHref cuts the id out of ".../acm/problem/{id}" (absolute or
// relative, with optional query/fragment).
func problemIDFromHref(href string) (string, bool) {
	index := strings.Index(href, problemLinkMarker)
	if index < 0 {
		return "", false
	}
	rest := href[index+len(problemLinkMarker):]
	if cut := strings.IndexAny(rest, "/?#"); cut >= 0 {
		rest = rest[:cut]
	}
	rest = strings.TrimSpace(rest)
	return rest, rest != ""
}

// parseSubmitTime parses the Asia/Shanghai wall clock and returns the instant in
// UTC (what OJD stores).
func parseSubmitTime(raw string) (time.Time, error) {
	parsed, err := time.ParseInLocation(submitTimeLayout, raw, shanghaiZone())
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid submit time %q", raw)
	}
	return parsed.UTC(), nil
}

// shanghaiZone returns a fresh fixed +08:00 location (no package-level state).
func shanghaiZone() *time.Location {
	return time.FixedZone("Asia/Shanghai", shanghaiOffsetSeconds)
}

// firstAnchor returns the first <a href="..."> in the subtree.
func firstAnchor(root *html.Node) *html.Node {
	var found *html.Node
	walkNodes(root, func(node *html.Node) {
		if found == nil && isElement(node, "a") && attrValue(node, "href") != "" {
			found = node
		}
	})
	return found
}

// hasProfileMarker reports whether the document looks like a public profile page
// (the legacy page had "my-state-item"/"次提交"); anything else is an error, not
// an empty history.
func hasProfileMarker(root *html.Node) bool {
	marked := false
	walkNodes(root, func(node *html.Node) {
		if isElement(node, "div") && hasClass(node, "my-state-item") {
			marked = true
		}
	})
	if marked {
		return true
	}
	return strings.Contains(textContent(root), "次提交")
}

// buildBatch converts parsed rows into the shared fetch contract. Verdicts stay
// raw; Solved only covers accepted rows present in this batch.
func buildBatch(rows []profileRow) fetch.Batch {
	submissions := make([]fetch.Submission, 0, len(rows))
	for _, row := range rows {
		submissions = append(submissions, fetch.Submission{
			ExternalSubmitID: strconv.FormatInt(row.ID, 10),
			ProblemKey:       row.ProblemKey,
			ProblemName:      row.ProblemName,
			Verdict:          row.Verdict,
			Language:         row.Language,
			SubmittedAt:      row.SubmittedAt,
		})
	}
	solved := fetch.DeriveSolved(submissions, isAccepted)
	return fetch.Batch{
		Platform:    string(ojkit.NowCoder),
		Submissions: submissions,
		Solved:      solved,
		FullHistory: true,
	}
}

// isAccepted recognizes the accepted verdicts NowCoder renders (the same aliases
// OJD normalizes); everything else stays non-AC for batch derivation.
func isAccepted(verdict string) bool {
	switch strings.ToUpper(strings.TrimSpace(verdict)) {
	case "答案正确", "通过", "AC", "ACCEPTED", "OK":
		return true
	default:
		return false
	}
}

// walkNodes visits a subtree depth-first.
func walkNodes(node *html.Node, visit func(*html.Node)) {
	visit(node)
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		walkNodes(child, visit)
	}
}

// isElement reports whether the node is an element with the given tag.
func isElement(node *html.Node, tag string) bool {
	return node.Type == html.ElementNode && node.Data == tag
}

// hasClass reports whether the element carries the exact CSS class.
func hasClass(node *html.Node, class string) bool {
	for _, field := range strings.Fields(attrValue(node, "class")) {
		if field == class {
			return true
		}
	}
	return false
}

// attrValue returns an attribute value ("" when absent).
func attrValue(node *html.Node, key string) string {
	for _, attribute := range node.Attr {
		if attribute.Key == key {
			return attribute.Val
		}
	}
	return ""
}

// normalizedText flattens and whitespace-normalizes the text of a cell.
func normalizedText(node *html.Node) string {
	return strings.Join(strings.Fields(textContent(node)), " ")
}

// textContent concatenates the text nodes of a subtree.
func textContent(node *html.Node) string {
	if node.Type == html.TextNode {
		return node.Data
	}
	var builder strings.Builder
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		builder.WriteString(textContent(child))
	}
	return builder.String()
}
