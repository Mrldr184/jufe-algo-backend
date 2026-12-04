package service

// 学号规则（docs/教学组织与任务系统/01-设计规格.md §4.1 / 决策 R21、R22、R25）：
//   7 位：0 + 入学年份后两位 + 学号后 4 位        例：0256853
//   10 位：22（固定） + 入学年份后两位 + 0 + 学号后 4 位   例：2202506853
// 换算：to10(s7) = "22" + s7[0:3] + "0" + s7[3:7]；to7(s10) = s10[2:5] + s10[6:10]。
// 校验：s7 必须匹配 ^0[0-9]{6}$；s10 必须匹配 ^220[0-9]{2}0[0-9]{4}$（即 s10[0:2]=="22" 且 s10[5]=='0'）。
//
// 实现为纯函数：认领注册、名单导入、后台改学号共用同一套换算，保证任一格式都能查重与展示。
// 若后续出现其他入学年样例，先补测试向量再改函数（风险 R-01）。

import (
	"fmt"
	"strings"
)

const (
	studentID7Length  = 7
	studentID10Length = 10
	// studentID10Prefix 10 位学号的固定前两位（负责人 R25 明确「22 固定不变」）。
	studentID10Prefix = "22"
)

// StudentNo 是归一化后的学号双格式快照。
type StudentNo struct {
	ID7  string
	ID10 string
}

// cleanStudentNoInput 清洗学号输入：去首尾空白（含全角空格）、去 Excel 文本前缀单引号、
// 把全角数字转半角。只做格式清洗，不做任何猜测性补全。
func cleanStudentNoInput(input string) string {
	s := strings.TrimSpace(input)
	s = strings.TrimSpace(strings.TrimPrefix(s, "'"))
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r >= '０' && r <= '９': // 全角数字 U+FF10 - U+FF19
			b.WriteRune(r - '０' + '0')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// IsValidStudentID7 判断 7 位学号格式：7 位数字且以 0 开头。
func IsValidStudentID7(s string) bool {
	if len(s) != studentID7Length || s[0] != '0' {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// IsValidStudentID10 判断 10 位学号格式：22 固定前缀 + 0 + 入学年后两位 + 0 + 学号后 4 位。
func IsValidStudentID10(s string) bool {
	if len(s) != studentID10Length || !strings.HasPrefix(s, studentID10Prefix) {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	// 位置 2 固定 0（对齐 7 位学号首位），位置 5 固定 0（校区/培养层次位）。
	return s[2] == '0' && s[5] == '0'
}

// ToStudentID10 把 7 位学号换算为 10 位学号。
func ToStudentID10(s7 string) (string, error) {
	s7 = cleanStudentNoInput(s7)
	if !IsValidStudentID7(s7) {
		return "", fmt.Errorf("7 位学号格式无效：应为 7 位数字且以 0 开头")
	}
	return studentID10Prefix + s7[0:3] + "0" + s7[3:7], nil
}

// ToStudentID7 把 10 位学号换算为 7 位学号。
func ToStudentID7(s10 string) (string, error) {
	s10 = cleanStudentNoInput(s10)
	if !IsValidStudentID10(s10) {
		return "", fmt.Errorf("10 位学号格式无效：应为 22 开头且第 6 位为 0")
	}
	return s10[2:5] + s10[6:10], nil
}

// NormalizeStudentNo 接受 7 位或 10 位学号，返回双格式快照；其它格式返回错误。
func NormalizeStudentNo(input string) (StudentNo, error) {
	raw := cleanStudentNoInput(input)
	switch len(raw) {
	case 0:
		return StudentNo{}, fmt.Errorf("学号不能为空")
	case studentID7Length:
		s10, err := ToStudentID10(raw)
		if err != nil {
			return StudentNo{}, err
		}
		return StudentNo{ID7: raw, ID10: s10}, nil
	case studentID10Length:
		s7, err := ToStudentID7(raw)
		if err != nil {
			return StudentNo{}, err
		}
		return StudentNo{ID7: s7, ID10: raw}, nil
	default:
		return StudentNo{}, fmt.Errorf("学号应为 7 位或 10 位")
	}
}
