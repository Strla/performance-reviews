package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/strla/performance-reviews/internal/clientip"
	"github.com/strla/performance-reviews/internal/database/db"
	"github.com/strla/performance-reviews/internal/emailaddress"
	"github.com/strla/performance-reviews/internal/jobs"
	"github.com/strla/performance-reviews/internal/policy"
)

// What the audit log records about people and departments, as subject.verb_past.
const (
	auditPersonCreated       = "person.created"
	auditPersonUpdated       = "person.updated"
	auditPersonRoleChanged   = "person.role_changed"
	auditPersonDeactivated   = "person.deactivated"
	auditPersonReactivated   = "person.reactivated"
	auditDepartmentCreated   = "department.created"
	auditDepartmentRenamed   = "department.renamed"
	auditDepartmentDeleted   = "department.deleted"
	auditSubjectPerson       = "person"
	auditSubjectDepartment   = "department"
	personNotFoundDetail     = "There is no such person."
	departmentNotFoundDetail = "There is no such department."
)

// refusal is a request the app turns down, with the status and problem to answer. Returned from a transaction, it
// also rolls the transaction back.
type refusal struct {
	status  int
	problem Problem
}

func (r *refusal) Error() string { return fmt.Sprintf("%d: %s", r.status, *r.problem.Detail) }

func refuse(status int, detail string) *refusal {
	return &refusal{status: status, problem: problem(status, detail)}
}

// conflict refuses a change that conflicts with the organization as it is, with the code that says how.
func conflict(code ProblemCode, detail string) *refusal {
	r := refuse(http.StatusConflict, detail)
	r.problem.Code = &code
	return r
}

var errSessionEnded = errors.New("the session ended")

func notAdmin() *refusal {
	return refuse(http.StatusForbidden, "Only admins can do this.")
}

// refusalOf returns the refusal that err stands for: one the handler made, or a change the database turned down
// because it conflicts with the organization's people and departments as they are. Any other error gives nil.
func refusalOf(err error) *refusal {
	if r, ok := errors.AsType[*refusal](err); ok {
		return r
	}

	pgErr, ok := errors.AsType[*pgconn.PgError](err)
	if !ok {
		return nil
	}
	switch pgErr.ConstraintName {
	case "people_organization_email_key":
		return conflict(ProblemCodeEmailTaken, "Someone else has this email address.")
	case "departments_organization_name_key":
		return conflict(ProblemCodeDepartmentTaken, "A department with this name exists.")
	case "people_manager_cycle":
		return conflict(ProblemCodeManagerCycle, "The manager reports to this person, directly or further down.")
	case "people_manager_not_self":
		return conflict(ProblemCodeManagerCycle, "A person cannot be their own manager.")
	case "people_manager_active":
		return conflict(ProblemCodeManagerInactive, "The manager is deactivated. Choose an active manager.")
	case "people_active_admin":
		return conflict(ProblemCodeLastAdmin, "The organization needs at least one active admin. Make someone else an admin first.")
	case "people_manager_fkey", "people_department_fkey":
		return refuse(http.StatusBadRequest, "The manager or the department does not exist.")
	default:
		return nil
	}
}

// withActor runs fn in one transaction as the signed-in person, and tells it who they are and what they may do.
func (s *Server) withActor(ctx context.Context, access pgx.TxAccessMode, fn func(q *db.Queries, tx pgx.Tx, actor policy.Actor) error) error {
	session, err := signedIn(ctx)
	if err != nil {
		return err
	}

	return s.store.AsSessionTx(ctx, session.TokenHash, access, func(q *db.Queries, tx pgx.Tx) error {
		row, err := q.CurrentActor(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			// The session ended after the session middleware checked it.
			return errSessionEnded
		}
		if err != nil {
			return fmt.Errorf("find the signed-in person: %w", err)
		}

		return fn(q, tx, policy.Actor{ID: row.ID, Role: policy.Role(row.Role)})
	})
}

// recordEvent adds to the audit log, in the change's transaction, something the signed-in person did to subject.
func recordEvent(ctx context.Context, q *db.Queries, action, subjectType string, subject uuid.UUID, details map[string]any) error {
	return recordEventAbout(ctx, q, action, subjectType, &subject, details)
}

// recordEventAbout is recordEvent for a subject that may have no ID, such as the organization.
func recordEventAbout(ctx context.Context, q *db.Queries, action, subjectType string, subject *uuid.UUID, details map[string]any) error {
	if details == nil {
		details = map[string]any{}
	}
	encoded, err := json.Marshal(details)
	if err != nil {
		return err
	}

	params := db.RecordAuditEventParams{Action: action, SubjectType: subjectType, SubjectID: subject, Details: encoded}
	if addr := clientip.From(ctx); addr.IsValid() {
		params.ClientIp = &addr
	}
	if err := q.RecordAuditEvent(ctx, params); err != nil {
		return fmt.Errorf("record %s: %w", action, err)
	}

	return nil
}

// notifyTx adds, in tx, the job that emails person a security notice about change, when the server sends email.
func (s *Server) notifyTx(ctx context.Context, tx pgx.Tx, args jobs.SendSecurityNoticeArgs) error {
	if !s.emailCodesOn() {
		return nil
	}

	args.At = time.Now()
	_, err := s.jobs.InsertTx(ctx, tx, args, nil)
	return err
}

// personRow is the person every query that returns one selects.
type personRow = db.GetPersonRow

func toPerson(row personRow) Person {
	return Person{
		Id:            row.ID,
		Name:          row.Name,
		Email:         row.Email,
		Title:         row.Title,
		DepartmentId:  row.DepartmentID,
		ManagerId:     row.ManagerID,
		Role:          PersonRole(row.Role),
		Status:        PersonStatus(row.Status),
		DeactivatedAt: row.DeactivatedAt,
	}
}

// personChange is a PersonChange after validation: spaces trimmed, the address normalized, an empty title none.
type personChange struct {
	name, email, role     string
	title                 *string
	departmentID, manager *uuid.UUID
}

// validatePersonChange returns the change, or why it is not valid.
func validatePersonChange(body *PersonChange) (personChange, string) {
	if body == nil {
		return personChange{}, "The request has no body."
	}

	change := personChange{
		name:         strings.TrimSpace(body.Name),
		role:         string(body.Role),
		departmentID: body.DepartmentId,
		manager:      body.ManagerId,
	}
	email, validEmail := emailaddress.Normalize(body.Email)
	change.email = email
	if body.Title != nil {
		if title := strings.TrimSpace(*body.Title); title != "" {
			change.title = &title
		}
	}

	switch {
	case !validLength(change.name):
		return personChange{}, fmt.Sprintf("The name must have 1 to %d characters.", maxNameLength)
	case !readable(change.name):
		return personChange{}, "The name contains a character that cannot be used, such as a control character."
	case !validEmail:
		return personChange{}, "Enter an email address such as name@example.com."
	case change.title != nil && !validLength(*change.title):
		return personChange{}, fmt.Sprintf("The job title can have at most %d characters.", maxNameLength)
	case change.title != nil && !readable(*change.title):
		return personChange{}, "The job title contains a character that cannot be used, such as a control character."
	case change.role != string(policy.Admin) && change.role != string(policy.Member):
		return personChange{}, "The role must be admin or member."
	}

	return change, ""
}

// ListPeople lists the organization's people: the active ones, and for admins the deactivated ones too.
func (s *Server) ListPeople(ctx context.Context, _ ListPeopleRequestObject) (ListPeopleResponseObject, error) {
	var people []Person
	err := s.withActor(ctx, pgx.ReadOnly, func(q *db.Queries, _ pgx.Tx, actor policy.Actor) error {
		rows, err := q.ListPeople(ctx, actor.May(policy.SeeDeactivatedPeople))
		people = make([]Person, len(rows))
		for i, row := range rows {
			people[i] = toPerson(personRow(row))
		}
		return err
	})
	if errors.Is(err, errSessionEnded) {
		return ListPeople401ApplicationProblemPlusJSONResponse{s.sessionEnded()}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list people: %w", err)
	}

	return ListPeople200JSONResponse(people), nil
}

// GetPerson returns one person, if the signed-in person may see them.
func (s *Server) GetPerson(ctx context.Context, request GetPersonRequestObject) (GetPersonResponseObject, error) {
	var person personRow
	err := s.withActor(ctx, pgx.ReadOnly, func(q *db.Queries, _ pgx.Tx, actor policy.Actor) error {
		var err error
		person, err = q.GetPerson(ctx, request.PersonId)
		if err == nil && person.Status != "active" && !actor.May(policy.SeeDeactivatedPeople) {
			return pgx.ErrNoRows
		}
		return err
	})
	switch {
	case errors.Is(err, errSessionEnded):
		return GetPerson401ApplicationProblemPlusJSONResponse{s.sessionEnded()}, nil
	case errors.Is(err, pgx.ErrNoRows):
		return GetPerson404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse(problem(http.StatusNotFound, personNotFoundDetail))}, nil
	case err != nil:
		return nil, fmt.Errorf("get a person: %w", err)
	}

	return GetPerson200JSONResponse(toPerson(person)), nil
}

// AddPerson adds a person, for an admin.
func (s *Server) AddPerson(ctx context.Context, request AddPersonRequestObject) (AddPersonResponseObject, error) {
	var added personRow
	err := s.withActor(ctx, pgx.ReadWrite, func(q *db.Queries, tx pgx.Tx, actor policy.Actor) error {
		if !actor.May(policy.ManagePeople) {
			return notAdmin()
		}
		change, invalid := validatePersonChange(request.Body)
		if invalid != "" {
			return refuse(http.StatusBadRequest, invalid)
		}

		row, err := q.AddPerson(ctx, db.AddPersonParams{
			Email: change.email, Name: change.name, Title: change.title, DepartmentID: change.departmentID,
			ManagerID: change.manager, Role: change.role,
		})
		if err != nil {
			return err
		}
		added = personRow(row)

		details := map[string]any{"role": added.Role, "manager_id": added.ManagerID, "department_id": added.DepartmentID}
		if err := recordEvent(ctx, q, auditPersonCreated, auditSubjectPerson, added.ID, details); err != nil {
			return err
		}
		if added.Role == string(policy.Admin) {
			return s.notifyTx(ctx, tx, jobs.SendSecurityNoticeArgs{PersonID: added.ID, Change: jobs.MadeAdmin})
		}
		return nil
	})
	if errors.Is(err, errSessionEnded) {
		return AddPerson401ApplicationProblemPlusJSONResponse{s.sessionEnded()}, nil
	}
	if r := refusalOf(err); r != nil {
		switch r.status {
		case http.StatusBadRequest:
			return AddPerson400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse(r.problem)}, nil
		case http.StatusForbidden:
			return AddPerson403ApplicationProblemPlusJSONResponse{NotAdminApplicationProblemPlusJSONResponse(r.problem)}, nil
		case http.StatusConflict:
			return AddPerson409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse(r.problem)}, nil
		}
	}
	if err != nil {
		return nil, fmt.Errorf("add a person: %w", err)
	}

	return AddPerson201JSONResponse(toPerson(added)), nil
}

// UpdatePerson replaces a person's details, for an admin, and tells the person about a changed email address or
// a new admin role.
func (s *Server) UpdatePerson(ctx context.Context, request UpdatePersonRequestObject) (UpdatePersonResponseObject, error) {
	var updated personRow
	err := s.withActor(ctx, pgx.ReadWrite, func(q *db.Queries, tx pgx.Tx, actor policy.Actor) error {
		if !actor.May(policy.ManagePeople) {
			return notAdmin()
		}
		change, invalid := validatePersonChange(request.Body)
		if invalid != "" {
			return refuse(http.StatusBadRequest, invalid)
		}

		row, err := q.GetPersonForUpdate(ctx, request.PersonId)
		if err != nil {
			return err
		}
		before := personRow(row)
		if before.Status != "active" && change.role == string(policy.Admin) && before.Role != change.role {
			return refuse(http.StatusBadRequest, "A deactivated person cannot become an admin. Reactivate them first.")
		}

		changed, err := q.UpdatePerson(ctx, db.UpdatePersonParams{
			ID: request.PersonId, Email: change.email, Name: change.name, Title: change.title,
			DepartmentID: change.departmentID, ManagerID: change.manager, Role: change.role,
		})
		if err != nil {
			return err
		}
		updated = personRow(changed)

		return s.recordPersonUpdate(ctx, q, tx, before, updated)
	})
	if errors.Is(err, errSessionEnded) {
		return UpdatePerson401ApplicationProblemPlusJSONResponse{s.sessionEnded()}, nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return UpdatePerson404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse(problem(http.StatusNotFound, personNotFoundDetail))}, nil
	}
	if r := refusalOf(err); r != nil {
		switch r.status {
		case http.StatusBadRequest:
			return UpdatePerson400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse(r.problem)}, nil
		case http.StatusForbidden:
			return UpdatePerson403ApplicationProblemPlusJSONResponse{NotAdminApplicationProblemPlusJSONResponse(r.problem)}, nil
		case http.StatusConflict:
			return UpdatePerson409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse(r.problem)}, nil
		}
	}
	if err != nil {
		return nil, fmt.Errorf("update a person: %w", err)
	}

	return UpdatePerson200JSONResponse(toPerson(updated)), nil
}

// recordPersonUpdate records what an update changed, and adds the notices it calls for. The audit log names the
// text fields that changed and the old and new IDs and roles, never the text itself.
func (s *Server) recordPersonUpdate(ctx context.Context, q *db.Queries, tx pgx.Tx, before, after personRow) error {
	var fields []string
	details := map[string]any{}
	if before.Name != after.Name {
		fields = append(fields, "name")
	}
	if before.Email != after.Email {
		fields = append(fields, "email")
	}
	if !equalPointers(before.Title, after.Title) {
		fields = append(fields, "title")
	}
	if !equalPointers(before.DepartmentID, after.DepartmentID) {
		fields = append(fields, "department_id")
		details["department_id"] = map[string]any{"from": before.DepartmentID, "to": after.DepartmentID}
	}
	if !equalPointers(before.ManagerID, after.ManagerID) {
		fields = append(fields, "manager_id")
		details["manager_id"] = map[string]any{"from": before.ManagerID, "to": after.ManagerID}
	}
	if len(fields) > 0 {
		details["fields"] = fields
		if err := recordEvent(ctx, q, auditPersonUpdated, auditSubjectPerson, after.ID, details); err != nil {
			return err
		}
	}

	if before.Role != after.Role {
		details := map[string]any{"from": before.Role, "to": after.Role}
		if err := recordEvent(ctx, q, auditPersonRoleChanged, auditSubjectPerson, after.ID, details); err != nil {
			return err
		}
		if after.Role == string(policy.Admin) {
			if err := s.notifyTx(ctx, tx, jobs.SendSecurityNoticeArgs{PersonID: after.ID, Change: jobs.MadeAdmin}); err != nil {
				return err
			}
		}
	}

	// Someone whose account an admin pointed at another address hears of it at the address they had.
	if before.Email != after.Email {
		return s.notifyTx(ctx, tx, jobs.SendSecurityNoticeArgs{PersonID: after.ID, Change: jobs.EmailChanged, OldEmail: before.Email})
	}

	return nil
}

func equalPointers[T comparable](a, b *T) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

// DeactivatePerson deactivates a person, for an admin. Their active direct reports move first: to the manager the
// request names, or to the person's own manager. When the new manager is one of the person's direct reports, as
// when someone takes over their manager's team, that report moves up to the person's manager first.
func (s *Server) DeactivatePerson(ctx context.Context, request DeactivatePersonRequestObject) (DeactivatePersonResponseObject, error) {
	var deactivated personRow
	err := s.withActor(ctx, pgx.ReadWrite, func(q *db.Queries, _ pgx.Tx, actor policy.Actor) error {
		if !actor.May(policy.ManagePeople) {
			return notAdmin()
		}
		if !actor.MayDeactivate(request.PersonId) {
			return conflict(ProblemCodeOwnAccount, "You cannot deactivate yourself. Ask another admin.")
		}

		row, err := q.GetPersonForUpdate(ctx, request.PersonId)
		if err != nil {
			return err
		}
		before := personRow(row)
		if before.Status != "active" {
			return conflict(ProblemCodeStatusUnchanged, "This person is already deactivated.")
		}

		newManager := before.ManagerID
		if request.Body != nil && request.Body.ReportsMoveTo != nil {
			newManager = request.Body.ReportsMoveTo
		}
		if newManager != nil && *newManager == before.ID {
			return refuse(http.StatusBadRequest, "The reports cannot move to the person who is being deactivated.")
		}
		if newManager != nil {
			successor, err := q.GetPersonForUpdate(ctx, *newManager)
			if errors.Is(err, pgx.ErrNoRows) {
				return refuse(http.StatusBadRequest, "The new manager does not exist.")
			}
			if err != nil {
				return err
			}
			if successor.ManagerID != nil && *successor.ManagerID == before.ID {
				if err := q.SetManager(ctx, db.SetManagerParams{ID: successor.ID, ManagerID: before.ManagerID}); err != nil {
					return err
				}
			}
		}

		moved, err := q.MoveDirectReports(ctx, db.MoveDirectReportsParams{ManagerID: &before.ID, NewManagerID: newManager})
		if err != nil {
			return err
		}

		changed, err := q.DeactivatePerson(ctx, before.ID)
		if err != nil {
			return err
		}
		deactivated = personRow(changed)

		details := map[string]any{"reports_moved": moved, "reports_moved_to": newManager}
		if before.Role != deactivated.Role {
			details["role"] = map[string]any{"from": before.Role, "to": deactivated.Role}
		}
		return recordEvent(ctx, q, auditPersonDeactivated, auditSubjectPerson, before.ID, details)
	})
	if errors.Is(err, errSessionEnded) {
		return DeactivatePerson401ApplicationProblemPlusJSONResponse{s.sessionEnded()}, nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return DeactivatePerson404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse(problem(http.StatusNotFound, personNotFoundDetail))}, nil
	}
	if r := refusalOf(err); r != nil {
		switch r.status {
		case http.StatusBadRequest:
			return DeactivatePerson400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse(r.problem)}, nil
		case http.StatusForbidden:
			return DeactivatePerson403ApplicationProblemPlusJSONResponse{NotAdminApplicationProblemPlusJSONResponse(r.problem)}, nil
		case http.StatusConflict:
			return DeactivatePerson409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse(r.problem)}, nil
		}
	}
	if err != nil {
		return nil, fmt.Errorf("deactivate a person: %w", err)
	}

	return DeactivatePerson200JSONResponse(toPerson(deactivated)), nil
}

// ReactivatePerson reactivates a deactivated person, for an admin, as a member.
func (s *Server) ReactivatePerson(ctx context.Context, request ReactivatePersonRequestObject) (ReactivatePersonResponseObject, error) {
	var reactivated personRow
	err := s.withActor(ctx, pgx.ReadWrite, func(q *db.Queries, _ pgx.Tx, actor policy.Actor) error {
		if !actor.May(policy.ManagePeople) {
			return notAdmin()
		}

		row, err := q.GetPersonForUpdate(ctx, request.PersonId)
		if err != nil {
			return err
		}
		before := personRow(row)
		if before.Status == "active" {
			return conflict(ProblemCodeStatusUnchanged, "This person is already active.")
		}

		changed, err := q.ReactivatePerson(ctx, before.ID)
		if err != nil {
			return err
		}
		reactivated = personRow(changed)

		details := map[string]any{}
		if !equalPointers(before.ManagerID, reactivated.ManagerID) {
			details["manager_id"] = map[string]any{"from": before.ManagerID, "to": reactivated.ManagerID}
		}
		return recordEvent(ctx, q, auditPersonReactivated, auditSubjectPerson, before.ID, details)
	})
	if errors.Is(err, errSessionEnded) {
		return ReactivatePerson401ApplicationProblemPlusJSONResponse{s.sessionEnded()}, nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ReactivatePerson404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse(problem(http.StatusNotFound, personNotFoundDetail))}, nil
	}
	if r := refusalOf(err); r != nil {
		switch r.status {
		case http.StatusForbidden:
			return ReactivatePerson403ApplicationProblemPlusJSONResponse{NotAdminApplicationProblemPlusJSONResponse(r.problem)}, nil
		case http.StatusConflict:
			return ReactivatePerson409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse(r.problem)}, nil
		}
	}
	if err != nil {
		return nil, fmt.Errorf("reactivate a person: %w", err)
	}

	return ReactivatePerson200JSONResponse(toPerson(reactivated)), nil
}

// validateDepartmentName returns the name trimmed, or why it is not valid.
func validateDepartmentName(body *DepartmentChange) (string, string) {
	if body == nil {
		return "", "The request has no body."
	}

	name := strings.TrimSpace(body.Name)
	switch {
	case !validLength(name):
		return "", fmt.Sprintf("The name must have 1 to %d characters.", maxNameLength)
	case !readable(name):
		return "", "The name contains a character that cannot be used, such as a control character."
	}

	return name, ""
}

// ListDepartments lists the organization's departments.
func (s *Server) ListDepartments(ctx context.Context, _ ListDepartmentsRequestObject) (ListDepartmentsResponseObject, error) {
	var departments []Department
	err := s.withActor(ctx, pgx.ReadOnly, func(q *db.Queries, _ pgx.Tx, _ policy.Actor) error {
		rows, err := q.ListDepartments(ctx)
		departments = make([]Department, len(rows))
		for i, row := range rows {
			departments[i] = Department{Id: row.ID, Name: row.Name, PeopleCount: row.PeopleCount}
		}
		return err
	})
	if errors.Is(err, errSessionEnded) {
		return ListDepartments401ApplicationProblemPlusJSONResponse{s.sessionEnded()}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list departments: %w", err)
	}

	return ListDepartments200JSONResponse(departments), nil
}

// AddDepartment adds a department, for an admin.
func (s *Server) AddDepartment(ctx context.Context, request AddDepartmentRequestObject) (AddDepartmentResponseObject, error) {
	var added db.AddDepartmentRow
	err := s.withActor(ctx, pgx.ReadWrite, func(q *db.Queries, _ pgx.Tx, actor policy.Actor) error {
		if !actor.May(policy.ManageDepartments) {
			return notAdmin()
		}
		name, invalid := validateDepartmentName(request.Body)
		if invalid != "" {
			return refuse(http.StatusBadRequest, invalid)
		}

		var err error
		added, err = q.AddDepartment(ctx, name)
		if err != nil {
			return err
		}
		// Department names are the organization's, not anyone's personal data, so the log keeps them.
		return recordEvent(ctx, q, auditDepartmentCreated, auditSubjectDepartment, added.ID, map[string]any{"name": added.Name})
	})
	if errors.Is(err, errSessionEnded) {
		return AddDepartment401ApplicationProblemPlusJSONResponse{s.sessionEnded()}, nil
	}
	if r := refusalOf(err); r != nil {
		switch r.status {
		case http.StatusBadRequest:
			return AddDepartment400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse(r.problem)}, nil
		case http.StatusForbidden:
			return AddDepartment403ApplicationProblemPlusJSONResponse{NotAdminApplicationProblemPlusJSONResponse(r.problem)}, nil
		case http.StatusConflict:
			return AddDepartment409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse(r.problem)}, nil
		}
	}
	if err != nil {
		return nil, fmt.Errorf("add a department: %w", err)
	}

	return AddDepartment201JSONResponse(Department{Id: added.ID, Name: added.Name, PeopleCount: 0}), nil
}

// RenameDepartment renames a department, for an admin.
func (s *Server) RenameDepartment(ctx context.Context, request RenameDepartmentRequestObject) (RenameDepartmentResponseObject, error) {
	var renamed Department
	err := s.withActor(ctx, pgx.ReadWrite, func(q *db.Queries, _ pgx.Tx, actor policy.Actor) error {
		if !actor.May(policy.ManageDepartments) {
			return notAdmin()
		}
		name, invalid := validateDepartmentName(request.Body)
		if invalid != "" {
			return refuse(http.StatusBadRequest, invalid)
		}

		before, err := q.GetDepartment(ctx, request.DepartmentId)
		if err != nil {
			return err
		}
		after, err := q.RenameDepartment(ctx, db.RenameDepartmentParams{ID: request.DepartmentId, Name: name})
		if err != nil {
			return err
		}
		if err := recordEvent(ctx, q, auditDepartmentRenamed, auditSubjectDepartment, after.ID, map[string]any{"from": before.Name, "to": after.Name}); err != nil {
			return err
		}

		rows, err := q.ListDepartments(ctx)
		for _, row := range rows {
			if row.ID == after.ID {
				renamed = Department{Id: row.ID, Name: row.Name, PeopleCount: row.PeopleCount}
			}
		}
		return err
	})
	if errors.Is(err, errSessionEnded) {
		return RenameDepartment401ApplicationProblemPlusJSONResponse{s.sessionEnded()}, nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return RenameDepartment404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse(problem(http.StatusNotFound, departmentNotFoundDetail))}, nil
	}
	if r := refusalOf(err); r != nil {
		switch r.status {
		case http.StatusBadRequest:
			return RenameDepartment400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse(r.problem)}, nil
		case http.StatusForbidden:
			return RenameDepartment403ApplicationProblemPlusJSONResponse{NotAdminApplicationProblemPlusJSONResponse(r.problem)}, nil
		case http.StatusConflict:
			return RenameDepartment409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse(r.problem)}, nil
		}
	}
	if err != nil {
		return nil, fmt.Errorf("rename a department: %w", err)
	}

	return RenameDepartment200JSONResponse(renamed), nil
}

// DeleteDepartment deletes a department, for an admin; its people stay, without a department.
func (s *Server) DeleteDepartment(ctx context.Context, request DeleteDepartmentRequestObject) (DeleteDepartmentResponseObject, error) {
	err := s.withActor(ctx, pgx.ReadWrite, func(q *db.Queries, _ pgx.Tx, actor policy.Actor) error {
		if !actor.May(policy.ManageDepartments) {
			return notAdmin()
		}

		before, err := q.GetDepartment(ctx, request.DepartmentId)
		if err != nil {
			return err
		}
		if _, err := q.DeleteDepartment(ctx, before.ID); err != nil {
			return err
		}
		return recordEvent(ctx, q, auditDepartmentDeleted, auditSubjectDepartment, before.ID, map[string]any{"name": before.Name})
	})
	if errors.Is(err, errSessionEnded) {
		return DeleteDepartment401ApplicationProblemPlusJSONResponse{s.sessionEnded()}, nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return DeleteDepartment404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse(problem(http.StatusNotFound, departmentNotFoundDetail))}, nil
	}
	if r := refusalOf(err); r != nil && r.status == http.StatusForbidden {
		return DeleteDepartment403ApplicationProblemPlusJSONResponse{NotAdminApplicationProblemPlusJSONResponse(r.problem)}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("delete a department: %w", err)
	}

	return DeleteDepartment204Response{}, nil
}
