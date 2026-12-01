package peopleimport

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"uuid"
)

// Person is someone the organization has, as a plan needs them.
type Person struct {
	ID           uuid.UUID
	Email        string
	Name         string
	Title        *string
	DepartmentID *uuid.UUID
	ManagerID    *uuid.UUID
	Role         string
	Status       string
}

// Department is one of the organization's departments.
type Department struct {
	ID   uuid.UUID
	Name string
}

// Organization is everyone and every department, deactivated people included.
type Organization struct {
	People      []Person
	Departments []Department
}

// Action is what importing does to a row's person.
type Action string

// The actions.
const (
	ActionCreate    Action = "create"
	ActionUpdate    Action = "update"
	ActionUnchanged Action = "unchanged"
	ActionError     Action = "error"
)

// Change is a field that importing changes, with the old and the new value as the preview shows them: names for
// managers and departments, "" for none.
type Change struct {
	Field Field
	From  string
	To    string
}

// PlannedRow is a row, what importing does to its person, and what it sets.
type PlannedRow struct {
	Row
	Action   Action
	Changes  []Change
	Warnings []Issue
	// PersonID is the person the row updates; nil for a new one.
	PersonID *uuid.UUID
	// What the person is after the import. Department is the department's name, which may be new; Manager is the
	// manager's folded address, "" for none.
	Title      *string
	Department string
	Manager    string
	FinalRole  string
}

// Summary counts the rows by action, and the problems and warnings.
type Summary struct {
	Create, Update, Unchanged, Errors, Warnings int
}

// Plan is what importing a file would do. It can be applied only without Problems and without any row in error.
type Plan struct {
	Delimiter      rune
	Problems       []Issue
	Warnings       []Issue
	Rows           []PlannedRow
	NewDepartments []string
	Summary        Summary
	// Hash fingerprints the plan, so that applying it can tell whether the organization changed since the preview.
	Hash string
}

// Applicable reports whether nothing stops the plan.
func (p Plan) Applicable() bool {
	return len(p.Problems) == 0 && p.Summary.Errors == 0
}

// MakePlan works out what importing file would do to org, for the admin actor. Rows match people by address.
// A column the file leaves out leaves that field alone; an empty cell in a column it has clears the field, except
// role, which a blank cell leaves as it is (or member, for someone new), so that no admin loses the role by
// accident. People who are not in the file stay as they are, and nobody's address is ever changed by an import.
func MakePlan(file File, org Organization, actor uuid.UUID) Plan {
	plan := Plan{Delimiter: file.Delimiter, Problems: file.Problems, Warnings: file.Warnings}
	if len(file.Problems) > 0 {
		plan.Hash = hash(plan)
		return plan
	}

	people := map[string]Person{}
	for _, person := range org.People {
		people[Fold(person.Email)] = person
	}
	departments := map[string]Department{}
	for _, department := range org.Departments {
		departments[Fold(department.Name)] = department
	}
	departmentNames := map[uuid.UUID]string{}
	for _, department := range org.Departments {
		departmentNames[department.ID] = department.Name
	}

	// Addresses that appear on more than one row.
	lines := map[string][]int{}
	for _, row := range file.Rows {
		if row.Email != "" {
			lines[Fold(row.Email)] = append(lines[Fold(row.Email)], row.Line)
		}
	}
	inFile := map[string]*PlannedRow{}
	plan.Rows = make([]PlannedRow, len(file.Rows))
	for i, row := range file.Rows {
		planned := &plan.Rows[i]
		planned.Row = row
		planned.Problems = slices.Clone(row.Problems)
		key := Fold(row.Email)
		if same := lines[key]; len(same) > 1 {
			others := slices.DeleteFunc(slices.Clone(same), func(line int) bool { return line == row.Line })
			planned.Problems = append(planned.Problems, Issue{Code: CodeEmailDuplicate, Field: FieldEmail, Value: row.Email, Lines: others})
		}
		if row.Email != "" {
			inFile[key] = planned
		}
	}

	// What each row sets, its manager resolved by address against the file and the organization.
	newDepartments := map[string]string{}
	for i := range plan.Rows {
		planned := &plan.Rows[i]
		key := Fold(planned.Email)
		existing, found := people[key]
		if found {
			planned.PersonID = &existing.ID
		}

		planned.Title = existing.Title
		if file.Present[FieldTitle] {
			planned.Title = nil
			if planned.Row.Title != "" {
				planned.Title = new(planned.Row.Title)
			}
		}

		if existing.DepartmentID != nil {
			planned.Department = departmentNames[*existing.DepartmentID]
		}
		if file.Present[FieldDepartment] {
			planned.Department = planned.Row.Department
			if existing, ok := departments[Fold(planned.Department)]; ok {
				planned.Department = existing.Name
			} else if planned.Department != "" {
				folded := Fold(planned.Department)
				if _, seen := newDepartments[folded]; !seen {
					newDepartments[folded] = planned.Department
					plan.NewDepartments = append(plan.NewDepartments, planned.Department)
					planned.Warnings = append(planned.Warnings, Issue{Code: CodeNewDepartment, Field: FieldDepartment, Value: planned.Department})
				}
				planned.Department = newDepartments[folded]
			}
		}

		if existing.ManagerID != nil {
			for _, person := range org.People {
				if person.ID == *existing.ManagerID {
					planned.Manager = Fold(person.Email)
				}
			}
		}
		if file.Present[FieldManagerEmail] {
			planned.Manager = Fold(planned.ManagerEmail)
			switch manager, inOrganization := people[planned.Manager]; {
			case planned.Manager == "":
			case planned.Manager == key:
				planned.Problems = append(planned.Problems, Issue{Code: CodeManagerSelf, Field: FieldManagerEmail})
			case inFile[planned.Manager] == nil && !inOrganization:
				planned.Problems = append(planned.Problems, Issue{Code: CodeManagerUnknown, Field: FieldManagerEmail, Value: planned.ManagerEmail})
			case inOrganization && manager.Status != "active":
				planned.Problems = append(planned.Problems, Issue{Code: CodeManagerInactive, Field: FieldManagerEmail, Value: planned.ManagerEmail})
			}
		}

		planned.FinalRole = "member"
		if found {
			planned.FinalRole = existing.Role
		}
		if file.Present[FieldRole] && planned.Role != "" {
			planned.FinalRole = planned.Role
		}

		if found && existing.Status != "active" {
			planned.Warnings = append(planned.Warnings, Issue{Code: CodeNotReactivated})
		}
		if !found {
			for _, person := range org.People {
				if strings.EqualFold(person.Name, planned.Name) {
					planned.Warnings = append(planned.Warnings, Issue{Code: CodeNameOfSomeoneElse, Value: person.Email})
					break
				}
			}
		}
	}

	plan.findLoops(people, inFile)
	plan.checkAdmins(people, actor)

	for i := range plan.Rows {
		planned := &plan.Rows[i]
		planned.Changes = changes(*planned, people, inFile, departmentNames)
		switch {
		case len(planned.Problems) > 0:
			planned.Action = ActionError
			plan.Summary.Errors++
		case planned.PersonID == nil:
			planned.Action = ActionCreate
			plan.Summary.Create++
		case len(planned.Changes) > 0:
			planned.Action = ActionUpdate
			plan.Summary.Update++
		default:
			planned.Action = ActionUnchanged
			plan.Summary.Unchanged++
		}
		plan.Summary.Warnings += len(planned.Warnings)
	}
	plan.Summary.Warnings += len(plan.Warnings)

	plan.Hash = hash(plan)
	return plan
}

// findLoops marks every row whose manager would lead back to them, following the managers the file sets and those
// the organization's other people keep.
func (p *Plan) findLoops(people map[string]Person, inFile map[string]*PlannedRow) {
	managerOf := map[string]string{}
	for key, person := range people {
		if person.ManagerID == nil {
			continue
		}
		for managerKey, manager := range people {
			if manager.ID == *person.ManagerID {
				managerOf[key] = managerKey
			}
		}
	}
	for key, planned := range inFile {
		managerOf[key] = planned.Manager
	}

	for key, planned := range inFile {
		if planned.Manager == key {
			// Being one's own manager has a message of its own.
			continue
		}
		seen := map[string]bool{key: true}
		chain := []string{nameOf(key, people, inFile)}
		for next := managerOf[key]; next != ""; next = managerOf[next] {
			chain = append(chain, nameOf(next, people, inFile))
			if next == key {
				planned.Problems = append(planned.Problems, Issue{Code: CodeManagerLoop, Field: FieldManagerEmail, Value: strings.Join(chain, " → ")})
				break
			}
			if seen[next] {
				break
			}
			seen[next] = true
		}
	}
}

func nameOf(key string, people map[string]Person, inFile map[string]*PlannedRow) string {
	if planned, ok := inFile[key]; ok && planned.Name != "" {
		return planned.Name
	}
	if person, ok := people[key]; ok {
		return person.Name
	}
	return key
}

// checkAdmins refuses a file that would leave no active admin, or take away the importing admin's own role.
func (p *Plan) checkAdmins(people map[string]Person, actor uuid.UUID) {
	admins := 0
	byRow := map[string]string{}
	for _, planned := range p.Rows {
		byRow[Fold(planned.Email)] = planned.FinalRole
	}
	for key, person := range people {
		role := person.Role
		if final, ok := byRow[key]; ok {
			role = final
		}
		if person.ID == actor && person.Role == "admin" && role != "admin" {
			p.Problems = append(p.Problems, Issue{Code: CodeOwnAdminRole})
		}
		if person.Status == "active" && role == "admin" {
			admins++
		}
	}
	for _, planned := range p.Rows {
		if planned.PersonID == nil && planned.FinalRole == "admin" {
			admins++
		}
	}
	if admins == 0 {
		p.Problems = append(p.Problems, Issue{Code: CodeLastAdmin})
	}
}

// changes lists what importing the row changes on its person, every field set for a new one.
func changes(planned PlannedRow, people map[string]Person, inFile map[string]*PlannedRow, departmentNames map[uuid.UUID]string) []Change {
	var before Person
	if planned.PersonID != nil {
		before = people[Fold(planned.Email)]
	}
	var list []Change
	add := func(field Field, from, to string) {
		if from != to {
			list = append(list, Change{Field: field, From: from, To: to})
		}
	}

	add(FieldName, before.Name, planned.Name)
	add(FieldTitle, deref(before.Title), deref(planned.Title))
	beforeDepartment := ""
	if before.DepartmentID != nil {
		beforeDepartment = departmentNames[*before.DepartmentID]
	}
	add(FieldDepartment, beforeDepartment, planned.Department)
	beforeManager := ""
	if before.ManagerID != nil {
		for _, person := range people {
			if person.ID == *before.ManagerID {
				beforeManager = person.Name
			}
		}
	}
	manager := ""
	if planned.Manager != "" {
		manager = nameOf(planned.Manager, people, inFile)
	}
	add(FieldManagerEmail, beforeManager, manager)
	add(FieldRole, before.Role, planned.FinalRole)
	if planned.PersonID == nil {
		list = slices.Insert(list, 0, Change{Field: FieldEmail, To: planned.Email})
	}
	return list
}

func deref(text *string) string {
	if text == nil {
		return ""
	}
	return *text
}

// hash fingerprints what the plan would do: the same file against the same organization gives the same hash.
func hash(plan Plan) string {
	type fingerprint struct {
		Problems []Issue
		Rows     []struct {
			Line     int
			Action   Action
			PersonID *uuid.UUID
			Changes  []Change
		}
		NewDepartments []string
	}
	value := fingerprint{Problems: plan.Problems, NewDepartments: plan.NewDepartments}
	for _, row := range plan.Rows {
		value.Rows = append(value.Rows, struct {
			Line     int
			Action   Action
			PersonID *uuid.UUID
			Changes  []Change
		}{row.Line, row.Action, row.PersonID, row.Changes})
	}
	encoded, _ := json.Marshal(value)
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}
