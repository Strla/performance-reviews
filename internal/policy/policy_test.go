package policy

import (
	"testing"
	"uuid"
)

func TestMay(t *testing.T) {
	t.Parallel()

	tests := []struct {
		action Action
		admin  bool
		member bool
	}{
		{SeeDeactivatedPeople, true, false},
		{ManagePeople, true, false},
		{ManageDepartments, true, false},
		{ReadAuditLog, true, false},
		{ReadStatus, true, false},
		{Action(0), false, false},
	}
	for _, test := range tests {
		for role, want := range map[Role]bool{Admin: test.admin, Member: test.member, Role("owner"): false} {
			if got := (Actor{ID: uuid.New(), Role: role}).May(test.action); got != want {
				t.Errorf("%s May(%d) = %t, want %t", role, test.action, got, want)
			}
		}
	}
}

func TestMayDeactivate(t *testing.T) {
	t.Parallel()

	admin := Actor{ID: uuid.New(), Role: Admin}
	member := Actor{ID: uuid.New(), Role: Member}
	someone := uuid.New()

	tests := []struct {
		name   string
		actor  Actor
		person uuid.UUID
		want   bool
	}{
		{"an admin, someone else", admin, someone, true},
		{"an admin, themself", admin, admin.ID, false},
		{"a member, someone else", member, someone, false},
		{"a member, themself", member, member.ID, false},
	}
	for _, test := range tests {
		if got := test.actor.MayDeactivate(test.person); got != test.want {
			t.Errorf("%s: MayDeactivate = %t, want %t", test.name, got, test.want)
		}
	}
}
