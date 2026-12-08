package domain

import (
	"strings"
	"time"
)

// Application statuses (08 §3 team_application: PENDING -> APPROVED/REJECTED/CANCELLED).
const (
	ApplicationPending   = "PENDING"
	ApplicationApproved  = "APPROVED"
	ApplicationRejected  = "REJECTED"
	ApplicationCancelled = "CANCELLED"
)

// Application is one team.team_applications row.
type Application struct {
	ID                string
	TeamID            string
	UserID            string
	Status            string
	Reason            string
	ReviewerID        string
	ReviewedAt        *time.Time
	ViewedByApplicant bool
	CreatedAt         time.Time
}

// ValidateApplicationStatusFilter normalises the list filter.
func ValidateApplicationStatusFilter(raw string) (string, error) {
	switch raw {
	case "", ApplicationPending, ApplicationApproved, ApplicationRejected, ApplicationCancelled:
		return raw, nil
	default:
		return "", Unprocessable("申请状态不合法。")
	}
}

// CheckPending rejects a decision on an application that is no longer PENDING.
func CheckPending(application Application) error {
	if application.Status != ApplicationPending {
		return FailedPrecondition("该申请已处理。")
	}
	return nil
}

// ValidateDecision accepts only the two reviewer outcomes (CANCELLED is the
// applicant's own action and never a review decision).
func ValidateDecision(raw string) (string, error) {
	switch raw {
	case ApplicationApproved, ApplicationRejected:
		return raw, nil
	default:
		return "", Unprocessable("审批结果必须是 APPROVED 或 REJECTED。")
	}
}

// CheckDecisionReason requires a non-empty reason when rejecting (08 §2.12 #2).
func CheckDecisionReason(decision, reason string) error {
	if decision == ApplicationRejected && strings.TrimSpace(reason) == "" {
		return Unprocessable("驳回申请时必须填写理由。")
	}
	return nil
}
