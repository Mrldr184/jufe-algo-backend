package domain

import "testing"

func TestValidateClaimInput(t *testing.T) {
	t.Parallel()
	sid, name, err := ValidateClaimInput(" 0256853 ", "  张三 ")
	if err != nil || sid != "2202506853" || name != "张三" {
		t.Fatalf("got %q/%q/%v", sid, name, err)
	}
	if _, _, err := ValidateClaimInput("123", "张三"); err == nil {
		t.Fatal("bad student id accepted")
	}
	if _, _, err := ValidateClaimInput("0256853", "  "); err == nil {
		t.Fatal("blank name accepted")
	}
}

func TestResolveClaim(t *testing.T) {
	t.Parallel()
	entries := []ClaimEntry{
		{Kind: RosterKindAdmin, StudentID: "2202506853", Name: "张三", ClassName: "软件工程251"},
		{Kind: RosterKindElective, StudentID: "2202506853", Name: "张三", ClassName: "算法选班A"},
	}
	tests := []struct {
		name      string
		entries   []ClaimEntry
		input     string
		claim     string
		wantCode  string
		wantAdmin string
	}{
		{name: "matched", entries: entries, input: "2202506853", claim: "张三", wantAdmin: "软件工程251"},
		{name: "name mismatch", entries: entries, input: "2202506853", claim: "李四", wantCode: CodeUnprocessable},
		{name: "not in roster", entries: nil, input: "2202506853", claim: "张三", wantCode: CodeNotFound},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			match, err := ResolveClaim(tc.entries, tc.input, tc.claim)
			if tc.wantCode != "" {
				code, ok := CodeOf(err)
				if !ok || code != tc.wantCode {
					t.Fatalf("code = %q/%v, want %s", code, ok, tc.wantCode)
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolveClaim: %v", err)
			}
			if match.AdminClass != tc.wantAdmin || match.ElectiveClass != "算法选班A" {
				t.Fatalf("match = %+v", match)
			}
		})
	}
}
