package domain

import (
	"github.com/google/uuid"

	"jufe-algo/internal/platform/authz"
)

// AuthorizeCreate applies the 《权限与可见性》 export rows:
//   - USER target uses export.create_self (Self: only the caller; TEACHER denied);
//   - CLASS/TEAM/TASK use export.create_class_team_task (ASSISTANT: own ELECTIVE
//     class only, 《权限与可见性》「助教限本人选班班」).
func AuthorizeCreate(principal authz.Principal, target TargetType, attrs authz.Attrs) error {
	switch target {
	case TargetUser:
		return authz.Authorize(principal, authz.ExportCreateSelf, attrs)
	case TargetClass, TargetTeam, TargetTask:
		return authz.Authorize(principal, authz.ExportCreateClassTeam, attrs)
	default:
		return ErrTargetIDRequired()
	}
}

// OwnedBy reports whether the requester owns the job (《权限与可见性》 export.download:
// 发起人). A non-owner must be rendered as 404, never 403.
func OwnedBy(requesterID, ownerID uuid.UUID) bool {
	return requesterID != uuid.Nil && requesterID == ownerID
}
