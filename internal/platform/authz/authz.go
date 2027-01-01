// Package authz is the single authorization decision point (《权限与可见性》, 《权限与可见性》).
//
// Policy is a table: Action (resource.verb) x Role -> Constraint. Use cases call
// Authorize as their first step; handlers never inspect roles themselves.
// Frontend guards are display-only and are NOT an authority (《权限与可见性》).
package authz

import (
	"context"
	"fmt"
	"sort"

	"github.com/google/uuid"

	"jufe-algo/internal/platform/problem"
)

// Role is the iam.users.role CHECK enum (《数据长什么样》).
type Role string

const (
	RoleStudent   Role = "STUDENT"
	RoleAssistant Role = "ASSISTANT"
	RoleAdmin     Role = "ADMIN"
	RoleTeacher   Role = "TEACHER"
)

// Roles returns all roles in a stable order (test/table iteration).
func Roles() []Role {
	return []Role{RoleStudent, RoleAssistant, RoleAdmin, RoleTeacher}
}

// Principal is the authenticated actor.
type Principal struct {
	UserID string
	Role   Role
	// Name is the display-name snapshot carried into audit rows (《数据长什么样》): it must
	// stay readable after the user row is renamed or deleted. No policy reads it, so
	// the zero value is valid (tests, system callers, unresolved identities).
	Name string
}

// UserUUID parses the principal's user id. A malformed id is treated like an
// anonymous caller (401) so use cases never run on a broken principal.
func (p Principal) UserUUID() (uuid.UUID, error) {
	id, err := uuid.Parse(p.UserID)
	if err != nil {
		return uuid.Nil, problem.ErrUnauthenticated("请先登录。")
	}
	return id, nil
}

// Attrs are the resource facts a constraint needs. Zero value means "none".
type Attrs struct {
	// OwnerID is the resource owner for Self constraints.
	OwnerID string
	// LeaderID is the team leader for SelfOrLeader constraints.
	LeaderID string
	// InAssistantScope reports whether the target belongs to a class the
	// assistant is attached to (《权限与可见性》: 助教=本人选班班).
	InAssistantScope bool
}

// Constraint is the per-role decision for one action.
type Constraint int

const (
	// Deny rejects the action for this role.
	Deny Constraint = iota
	// Any allows the action for any principal with this role.
	Any
	// Self allows only when the principal owns the resource.
	Self
	// SelfOrLeader allows the owner or the team leader.
	SelfOrLeader
	// AssistantScope allows staff-wide for ADMIN/TEACHER and only in-scope for ASSISTANT.
	AssistantScope
)

// Authorize is the only authorization entry point.
//
// Unknown actions are a programming error (500), not a user error: the vocabulary
// is closed by the Action constants below.
func Authorize(principal Principal, action Action, attrs Attrs) error {
	if principal.UserID == "" || principal.Role == "" {
		return problem.ErrUnauthenticated("请先登录。")
	}
	byRole, ok := policies[action]
	if !ok {
		return problem.ErrInternal(fmt.Sprintf("unknown authz action %q", action))
	}
	if allows(byRole[principal.Role], principal, attrs) {
		return nil
	}
	return problem.ErrForbidden("无权执行该操作。")
}

// allows evaluates one constraint. Missing role entries default to Deny.
func allows(constraint Constraint, principal Principal, attrs Attrs) bool {
	switch constraint {
	case Any:
		return true
	case Self:
		return attrs.OwnerID != "" && attrs.OwnerID == principal.UserID
	case SelfOrLeader:
		if attrs.OwnerID != "" && attrs.OwnerID == principal.UserID {
			return true
		}
		return attrs.LeaderID != "" && attrs.LeaderID == principal.UserID
	case AssistantScope:
		if principal.Role == RoleAssistant {
			return attrs.InAssistantScope
		}
		return true
	default:
		return false
	}
}

// Can reports whether the principal may perform action, without building an error.
// Prefer Authorize in use cases; Can is for UI hints and tests.
func Can(principal Principal, action Action, attrs Attrs) bool {
	byRole, ok := policies[action]
	if !ok {
		return false
	}
	return allows(byRole[principal.Role], principal, attrs)
}

// Actions returns every action in the policy table, sorted (table-driven tests).
func Actions() []Action {
	actions := make([]Action, 0, len(policies))
	for action := range policies {
		actions = append(actions, action)
	}
	sort.Slice(actions, func(i, j int) bool { return actions[i] < actions[j] })
	return actions
}

// principalKey is unexported so only this package can store or read the caller.
type principalKey struct{}

// WithPrincipal returns a context carrying the authenticated caller.
func WithPrincipal(ctx context.Context, principal Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, principal)
}

// FromContext returns the authenticated caller, or the contract 401 when the
// request never went through the private login gate.
func FromContext(ctx context.Context) (Principal, error) {
	principal, ok := ctx.Value(principalKey{}).(Principal)
	if !ok || principal.UserID == "" {
		return Principal{}, problem.ErrUnauthenticated("请先登录。")
	}
	return principal, nil
}
