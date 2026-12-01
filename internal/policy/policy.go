// Package policy says who may do what. Every rule about what a person may see or change lives here, with a test
// for each role, and the handlers ask it before they act; the database's row-level security refuses the same
// things again, so a handler that forgot to ask still changes nothing.
package policy

import "uuid"

// Role is what a person is in their organization. Managers are not a role: anyone with reports is one.
type Role string

// The roles.
const (
	Admin  Role = "admin"
	Member Role = "member"
)

// Action is something a person may be allowed to do.
type Action int

// The actions.
const (
	// SeeDeactivatedPeople lists and opens the people who were deactivated.
	SeeDeactivatedPeople Action = iota + 1
	// ManagePeople adds people and changes their details, roles and managers, and deactivates and reactivates them.
	ManagePeople
	// ManageDepartments adds, renames and deletes departments.
	ManageDepartments
	// ReadAuditLog reads the audit log.
	ReadAuditLog
	// ReadStatus reads how the server, its database, email and background jobs are doing.
	ReadStatus
)

// Actor is the signed-in person a request acts for.
type Actor struct {
	ID   uuid.UUID
	Role Role
}

// May reports whether the actor may take action.
func (a Actor) May(action Action) bool {
	switch action {
	case SeeDeactivatedPeople, ManagePeople, ManageDepartments, ReadAuditLog, ReadStatus:
		return a.Role == Admin
	default:
		return false
	}
}

// MayDeactivate reports whether the actor may deactivate person: an admin may deactivate anyone but themself, so
// that nobody locks themself out by accident.
func (a Actor) MayDeactivate(person uuid.UUID) bool {
	return a.May(ManagePeople) && person != a.ID
}
