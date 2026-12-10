package domain

import "testing"

// TestValidateClaimInput 覆盖 08 §2.2 / D1：认领只收规范的 10 位学号。
func TestValidateClaimInput(t *testing.T) {
	t.Parallel()
	sid, name, err := ValidateClaimInput(" 2202506853 ", "  张三 ")
	if err != nil || sid != "2202506853" || name != "张三" {
		t.Fatalf("got %q/%q/%v", sid, name, err)
	}
	// 7 位输入不再归一：必须 400，而不是悄悄补成 10 位。
	for _, raw := range []string{"0256853", "1256853", "220250685", "22025068531", "２２０２５０６８５３", ""} {
		if _, _, err := ValidateClaimInput(raw, "张三"); err == nil {
			t.Errorf("student id %q must be rejected (claim accepts canonical 10 digits only)", raw)
		} else if code, ok := CodeOf(err); !ok || code != CodeInvalidArgument {
			t.Errorf("student id %q code = %q/%v, want INVALID_ARGUMENT", raw, code, ok)
		}
	}
	if _, _, err := ValidateClaimInput("2202506853", "  "); err == nil {
		t.Fatal("blank name accepted")
	}
}

// TestMatchClaimName 覆盖 08 §2.2 #4：姓名按 trim 后精确匹配。
func TestMatchClaimName(t *testing.T) {
	t.Parallel()
	student := Student{StudentID: "2202506853", Name: "张三"}
	for _, name := range []string{"张三", "  张三  ", "　张三　"} {
		if err := MatchClaimName(student, name); err != nil {
			t.Errorf("padded name %q must match after trim: %v", name, err)
		}
	}
	if err := MatchClaimName(student, "李四"); err == nil {
		t.Fatal("name mismatch accepted")
	} else if code, ok := CodeOf(err); !ok || code != CodeUnprocessable {
		t.Fatalf("name mismatch code = %q, want UNPROCESSABLE", code)
	}
	// 内部空白不是首尾空白：不得过度宽容。
	if err := MatchClaimName(student, "张 三"); err == nil {
		t.Fatal("internal whitespace must still fail")
	}
}
