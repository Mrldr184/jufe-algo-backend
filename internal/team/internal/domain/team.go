package domain

import (
	"strings"
	"time"
	"unicode/utf8"
)

// R-W4-12: 队名 1..32（去首尾空格后），简介 ≤500，公告 ≤2000。
const (
	MaxTeamNameLength     = 32
	MaxIntroLength        = 500
	MaxAnnouncementLength = 2000
	// MaxMembers counts the leader: 08 §2.12 #1 含队长 ≤10.
	MaxMembers = 10
)

// Team statuses (07 §3.4 CHECK).
const (
	TeamStatusActive    = "ACTIVE"
	TeamStatusDisbanded = "DISBANDED"
)

// Member roles (07 §3.4 CHECK).
const (
	MemberRoleLeader = "LEADER"
	MemberRoleMember = "MEMBER"
)

// Team is one team.teams row.
type Team struct {
	ID           string
	Name         string
	Intro        string
	Announcement string
	LeaderID     string
	Status       string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// IsActive reports whether the team still accepts members/applications.
func (t Team) IsActive() bool { return t.Status == TeamStatusActive }

// Member is one team.team_members row.
type Member struct {
	TeamID   string
	UserID   string
	Role     string
	JoinedAt time.Time
}

// ValidateTeamName trims and bounds the name (R-W4-12).
func ValidateTeamName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", Unprocessable("队名不能为空。")
	}
	if utf8.RuneCountInString(name) > MaxTeamNameLength {
		return "", Unprocessable("队名长度不能超过 %d 个字符。", MaxTeamNameLength)
	}
	return name, nil
}

// ValidateIntro trims and bounds the intro (R-W4-12).
func ValidateIntro(raw string) (string, error) {
	intro := strings.TrimSpace(raw)
	if utf8.RuneCountInString(intro) > MaxIntroLength {
		return "", Unprocessable("团队简介长度不能超过 %d 个字符。", MaxIntroLength)
	}
	return intro, nil
}

// ValidateAnnouncement trims and bounds the announcement (R-W4-12).
func ValidateAnnouncement(raw string) (string, error) {
	announcement := strings.TrimSpace(raw)
	if utf8.RuneCountInString(announcement) > MaxAnnouncementLength {
		return "", Unprocessable("团队公告长度不能超过 %d 个字符。", MaxAnnouncementLength)
	}
	return announcement, nil
}

// ValidateTeamStatusFilter normalises the list filter ("" means ACTIVE at the
// use-case layer; the repository only sees a concrete status or "").
func ValidateTeamStatusFilter(raw string) (string, error) {
	switch raw {
	case "", TeamStatusActive, TeamStatusDisbanded:
		return raw, nil
	default:
		return "", Unprocessable("团队状态必须是 ACTIVE 或 DISBANDED。")
	}
}

// CheckTeamActive rejects writes against a disbanded team.
func CheckTeamActive(team Team) error {
	if !team.IsActive() {
		return FailedPrecondition("团队已解散。")
	}
	return nil
}

// CheckCapacity enforces the member ceiling including the leader.
func CheckCapacity(currentMembers int) error {
	if currentMembers >= MaxMembers {
		return FailedPrecondition("团队成员已达上限 %d 人。", MaxMembers)
	}
	return nil
}

// CheckLeaderCanLeave enforces "组长必须先转让才能退出" (08 §2.12 #3).
func CheckLeaderCanLeave(member Member) error {
	if member.Role == MemberRoleLeader {
		return FailedPrecondition("组长必须先转让团队才能退出。")
	}
	return nil
}

// CheckKickable forbids removing the leader; disband or transfer first.
func CheckKickable(member Member) error {
	if member.Role == MemberRoleLeader {
		return FailedPrecondition("不能移除组长，请先转让或解散团队。")
	}
	return nil
}

// CheckTransferTarget requires the target to be a member of the same team.
func CheckTransferTarget(actorID string, target Member) error {
	if target.UserID == "" {
		return FailedPrecondition("转让目标必须是本队成员。")
	}
	if target.UserID == actorID {
		return Unprocessable("不能把团队转让给自己。")
	}
	return nil
}

// CheckAlreadyLeader rejects a transfer whose target already leads the team.
func CheckAlreadyLeader(target Member) error {
	if target.Role == MemberRoleLeader {
		return Unprocessable("该成员已经是组长。")
	}
	return nil
}

// CheckDisbandConfirm enforces the二次确认队名 rule (422 on mismatch).
func CheckDisbandConfirm(name, confirmName string) error {
	if confirmName != name {
		return Unprocessable("确认队名与团队名称不一致。")
	}
	return nil
}
