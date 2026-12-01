package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"

	"github.com/strla/performance-reviews/internal/database/db"
	"github.com/strla/performance-reviews/internal/jobs"
	"github.com/strla/performance-reviews/internal/peopleimport"
	"github.com/strla/performance-reviews/internal/policy"
)

// What the audit log records about imports and exports.
const (
	auditPeopleImported      = "people_import.applied"
	auditPeopleExported      = "people.exported"
	auditSubjectOrganization = "organization"
	importSource             = "import"
)

// organizationForImport loads everyone, deactivated people included, and every department, as an import plans
// against them.
func organizationForImport(ctx context.Context, q *db.Queries) (peopleimport.Organization, error) {
	people, err := q.ListPeople(ctx, true)
	if err != nil {
		return peopleimport.Organization{}, err
	}
	departments, err := q.ListDepartments(ctx)
	if err != nil {
		return peopleimport.Organization{}, err
	}

	org := peopleimport.Organization{}
	for _, person := range people {
		org.People = append(org.People, peopleimport.Person{
			ID: person.ID, Email: person.Email, Name: person.Name, Title: person.Title, DepartmentID: person.DepartmentID,
			ManagerID: person.ManagerID, Role: person.Role, Status: person.Status,
		})
	}
	for _, department := range departments {
		org.Departments = append(org.Departments, peopleimport.Department{ID: department.ID, Name: department.Name})
	}
	return org, nil
}

// PreviewPeopleImport says what importing a CSV file of people would do, for an admin, and changes nothing.
func (s *Server) PreviewPeopleImport(ctx context.Context, request PreviewPeopleImportRequestObject) (PreviewPeopleImportResponseObject, error) {
	var preview PeopleImportPreview
	err := s.withActor(ctx, pgx.ReadOnly, func(q *db.Queries, _ pgx.Tx, actor policy.Actor) error {
		if !actor.May(policy.ManagePeople) {
			return notAdmin()
		}
		if request.Body == nil {
			return refuse(http.StatusBadRequest, "The request has no body.")
		}

		org, err := organizationForImport(ctx, q)
		if err != nil {
			return err
		}
		preview = toImportPreview(peopleimport.MakePlan(peopleimport.Parse(request.Body.Csv), org, actor.ID))
		return nil
	})
	if errors.Is(err, errSessionEnded) {
		return PreviewPeopleImport401ApplicationProblemPlusJSONResponse{s.sessionEnded()}, nil
	}
	if r := refusalOf(err); r != nil {
		switch r.status {
		case http.StatusBadRequest:
			return PreviewPeopleImport400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse(r.problem)}, nil
		case http.StatusForbidden:
			return PreviewPeopleImport403ApplicationProblemPlusJSONResponse{NotAdminApplicationProblemPlusJSONResponse(r.problem)}, nil
		}
	}
	if err != nil {
		return nil, fmt.Errorf("preview a people import: %w", err)
	}

	return PreviewPeopleImport200JSONResponse(preview), nil
}

// ImportPeople imports a CSV file of people for an admin, all rows or none, if it does what its preview showed.
func (s *Server) ImportPeople(ctx context.Context, request ImportPeopleRequestObject) (ImportPeopleResponseObject, error) {
	var result PeopleImportResult
	err := s.withActor(ctx, pgx.ReadWrite, func(q *db.Queries, tx pgx.Tx, actor policy.Actor) error {
		if !actor.May(policy.ManagePeople) {
			return notAdmin()
		}
		if request.Body == nil || request.Body.PlanHash == nil {
			return refuse(http.StatusBadRequest, "The request needs the file and the planHash of its preview.")
		}

		// The plan is made again under the lock that every change to people takes, so it cannot change between
		// checking it and applying it.
		if err := q.LockReportingLines(ctx); err != nil {
			return err
		}
		org, err := organizationForImport(ctx, q)
		if err != nil {
			return err
		}
		plan := peopleimport.MakePlan(peopleimport.Parse(request.Body.Csv), org, actor.ID)
		if !plan.Applicable() || plan.Hash != *request.Body.PlanHash {
			return conflict(ProblemCodePlanChanged, "Importing the file would no longer do what its preview showed. Check the preview again.")
		}

		result, err = s.applyImport(ctx, q, tx, plan, org, request.Body.Csv)
		return err
	})
	if errors.Is(err, errSessionEnded) {
		return ImportPeople401ApplicationProblemPlusJSONResponse{s.sessionEnded()}, nil
	}
	if r := refusalOf(err); r != nil {
		switch r.status {
		case http.StatusBadRequest:
			return ImportPeople400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse(r.problem)}, nil
		case http.StatusForbidden:
			return ImportPeople403ApplicationProblemPlusJSONResponse{NotAdminApplicationProblemPlusJSONResponse(r.problem)}, nil
		case http.StatusConflict:
			return ImportPeople409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse(r.problem)}, nil
		}
	}
	if err != nil {
		return nil, fmt.Errorf("import people: %w", err)
	}

	return ImportPeople200JSONResponse(result), nil
}

// applyImport carries out plan. New departments and people come first; then one statement sets every changed
// person's details and manager, so that the database checks and rebuilds the reporting lines once, on the final
// state, whatever order the file lists people in.
func (s *Server) applyImport(ctx context.Context, q *db.Queries, tx pgx.Tx, plan peopleimport.Plan, org peopleimport.Organization, csv string) (PeopleImportResult, error) {
	departmentIDs := map[string]uuid.UUID{}
	departmentNames := map[uuid.UUID]string{}
	for _, department := range org.Departments {
		departmentIDs[peopleimport.Fold(department.Name)] = department.ID
		departmentNames[department.ID] = department.Name
	}
	for _, name := range plan.NewDepartments {
		added, err := q.AddDepartment(ctx, name)
		if err != nil {
			return PeopleImportResult{}, err
		}
		departmentIDs[peopleimport.Fold(name)] = added.ID
		if err := recordEvent(ctx, q, auditDepartmentCreated, auditSubjectDepartment, added.ID, map[string]any{"name": added.Name, "source": importSource}); err != nil {
			return PeopleImportResult{}, err
		}
	}

	ids := map[string]uuid.UUID{}
	before := map[uuid.UUID]peopleimport.Person{}
	for _, person := range org.People {
		ids[peopleimport.Fold(person.Email)] = person.ID
		before[person.ID] = person
	}
	departmentOf := func(name string) *uuid.UUID {
		if name == "" {
			return nil
		}
		id := departmentIDs[peopleimport.Fold(name)]
		return &id
	}

	var result PeopleImportResult
	for _, row := range plan.Rows {
		if row.Action != peopleimport.ActionCreate {
			continue
		}
		added, err := q.AddPerson(ctx, db.AddPersonParams{Email: row.Email, Name: row.Name, Title: row.Title, DepartmentID: departmentOf(row.Department), Role: row.FinalRole})
		if err != nil {
			return PeopleImportResult{}, err
		}
		ids[peopleimport.Fold(row.Email)] = added.ID
		result.Created++
		details := map[string]any{"role": added.Role, "department_id": added.DepartmentID, "source": importSource}
		if err := recordEvent(ctx, q, auditPersonCreated, auditSubjectPerson, added.ID, details); err != nil {
			return PeopleImportResult{}, err
		}
		if added.Role == string(policy.Admin) {
			if err := s.notifyTx(ctx, tx, jobs.SendSecurityNoticeArgs{PersonID: added.ID, Change: jobs.MadeAdmin}); err != nil {
				return PeopleImportResult{}, err
			}
		}
	}

	var update db.UpdateImportedPeopleParams
	for _, row := range plan.Rows {
		if row.Action != peopleimport.ActionUpdate && (row.Action != peopleimport.ActionCreate || row.Manager == "") {
			continue
		}
		var none uuid.UUID
		department, manager := none, none
		if id := departmentOf(row.Department); id != nil {
			department = *id
		}
		if row.Manager != "" {
			manager = ids[row.Manager]
		}
		update.Ids = append(update.Ids, ids[peopleimport.Fold(row.Email)])
		update.Names = append(update.Names, row.Name)
		update.Titles = append(update.Titles, deref(row.Title))
		update.DepartmentIds = append(update.DepartmentIds, department)
		update.ManagerIds = append(update.ManagerIds, manager)
		update.Roles = append(update.Roles, row.FinalRole)
	}
	if len(update.Ids) > 0 {
		if _, err := q.UpdateImportedPeople(ctx, update); err != nil {
			return PeopleImportResult{}, err
		}
	}

	for _, row := range plan.Rows {
		switch row.Action {
		case peopleimport.ActionUnchanged:
			result.Unchanged++
		case peopleimport.ActionUpdate:
			result.Updated++
			if err := s.recordImportedUpdate(ctx, q, tx, row, before[*row.PersonID], departmentOf(row.Department), ids); err != nil {
				return PeopleImportResult{}, err
			}
		}
	}

	sum := sha256.Sum256([]byte(csv))
	details := map[string]any{"created": result.Created, "updated": result.Updated, "unchanged": result.Unchanged, "file_sha256": hex.EncodeToString(sum[:])}
	if err := recordOrganizationEvent(ctx, q, auditPeopleImported, details); err != nil {
		return PeopleImportResult{}, err
	}

	return result, nil
}

// recordImportedUpdate records what an import changed on an existing person, as an edit would, and tells someone
// made an admin.
func (s *Server) recordImportedUpdate(ctx context.Context, q *db.Queries, tx pgx.Tx, row peopleimport.PlannedRow, before peopleimport.Person, department *uuid.UUID, ids map[string]uuid.UUID) error {
	var fields []string
	details := map[string]any{"source": importSource}
	for _, change := range row.Changes {
		switch change.Field {
		case peopleimport.FieldName:
			fields = append(fields, "name")
		case peopleimport.FieldTitle:
			fields = append(fields, "title")
		case peopleimport.FieldDepartment:
			fields = append(fields, "department_id")
			details["department_id"] = map[string]any{"from": before.DepartmentID, "to": department}
		case peopleimport.FieldManagerEmail:
			fields = append(fields, "manager_id")
			var manager *uuid.UUID
			if row.Manager != "" {
				manager = new(ids[row.Manager])
			}
			details["manager_id"] = map[string]any{"from": before.ManagerID, "to": manager}
		}
	}
	if len(fields) > 0 {
		details["fields"] = fields
		if err := recordEvent(ctx, q, auditPersonUpdated, auditSubjectPerson, before.ID, details); err != nil {
			return err
		}
	}

	if before.Role == row.FinalRole {
		return nil
	}
	if err := recordEvent(ctx, q, auditPersonRoleChanged, auditSubjectPerson, before.ID, map[string]any{"from": before.Role, "to": row.FinalRole, "source": importSource}); err != nil {
		return err
	}
	if row.FinalRole == string(policy.Admin) {
		return s.notifyTx(ctx, tx, jobs.SendSecurityNoticeArgs{PersonID: before.ID, Change: jobs.MadeAdmin})
	}
	return nil
}

// recordOrganizationEvent adds to the audit log something the signed-in person did to the organization as a whole.
func recordOrganizationEvent(ctx context.Context, q *db.Queries, action string, details map[string]any) error {
	return recordEventAbout(ctx, q, action, auditSubjectOrganization, nil, details)
}

func deref(text *string) string {
	if text == nil {
		return ""
	}
	return *text
}

// csvDelimiter is the separator a request asks for: a comma unless it asks for a semicolon.
func csvDelimiter(semicolon bool) rune {
	if semicolon {
		return ';'
	}
	return ','
}

// GetPeopleImportTemplate returns the header row of a people CSV file.
func (s *Server) GetPeopleImportTemplate(_ context.Context, request GetPeopleImportTemplateRequestObject) (GetPeopleImportTemplateResponseObject, error) {
	semicolon := request.Params.Delimiter != nil && *request.Params.Delimiter == "semicolon"
	var file bytes.Buffer
	if err := peopleimport.Write(&file, csvDelimiter(semicolon), [][]string{peopleimport.Header()}); err != nil {
		return nil, fmt.Errorf("write the import template: %w", err)
	}

	return GetPeopleImportTemplate200TextcsvResponse{
		Body:          &file,
		ContentLength: int64(file.Len()),
		Headers:       GetPeopleImportTemplate200ResponseHeaders{ContentDisposition: new(`attachment; filename="people-template.csv"`)},
	}, nil
}

// ExportPeople returns the active people as a CSV file with the import's columns, for an admin.
func (s *Server) ExportPeople(ctx context.Context, request ExportPeopleRequestObject) (ExportPeopleResponseObject, error) {
	semicolon := request.Params.Delimiter != nil && *request.Params.Delimiter == "semicolon"
	var file bytes.Buffer
	err := s.withActor(ctx, pgx.ReadWrite, func(q *db.Queries, _ pgx.Tx, actor policy.Actor) error {
		if !actor.May(policy.ManagePeople) {
			return notAdmin()
		}

		people, err := q.ListPeople(ctx, false)
		if err != nil {
			return err
		}
		departments, err := q.ListDepartments(ctx)
		if err != nil {
			return err
		}
		emails := map[uuid.UUID]string{}
		for _, person := range people {
			emails[person.ID] = person.Email
		}
		departmentNames := map[uuid.UUID]string{}
		for _, department := range departments {
			departmentNames[department.ID] = department.Name
		}

		slices.SortFunc(people, func(a, b db.ListPeopleRow) int {
			return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		})
		rows := [][]string{peopleimport.Header()}
		for _, person := range people {
			department, manager := "", ""
			if person.DepartmentID != nil {
				department = departmentNames[*person.DepartmentID]
			}
			if person.ManagerID != nil {
				manager = emails[*person.ManagerID]
			}
			rows = append(rows, []string{person.Email, person.Name, deref(person.Title), department, manager, person.Role})
		}
		if err := peopleimport.Write(&file, csvDelimiter(semicolon), rows); err != nil {
			return err
		}

		return recordOrganizationEvent(ctx, q, auditPeopleExported, map[string]any{"people": len(people)})
	})
	if errors.Is(err, errSessionEnded) {
		return ExportPeople401ApplicationProblemPlusJSONResponse{s.sessionEnded()}, nil
	}
	if r := refusalOf(err); r != nil && r.status == http.StatusForbidden {
		return ExportPeople403ApplicationProblemPlusJSONResponse{NotAdminApplicationProblemPlusJSONResponse(r.problem)}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("export people: %w", err)
	}

	name := fmt.Sprintf(`attachment; filename="people-%s.csv"`, time.Now().UTC().Format("2006-01-02"))
	return ExportPeople200TextcsvResponse{
		Body:          &file,
		ContentLength: int64(file.Len()),
		Headers:       ExportPeople200ResponseHeaders{ContentDisposition: &name},
	}, nil
}

// toImportPreview turns a plan into the API's preview.
func toImportPreview(plan peopleimport.Plan) PeopleImportPreview {
	preview := PeopleImportPreview{
		Problems:       toImportIssues(plan.Problems),
		Warnings:       toImportIssues(plan.Warnings),
		Rows:           make([]PeopleImportRow, len(plan.Rows)),
		NewDepartments: append([]string{}, plan.NewDepartments...),
		Summary: PeopleImportSummary{
			Create: plan.Summary.Create, Update: plan.Summary.Update, Unchanged: plan.Summary.Unchanged,
			Errors: plan.Summary.Errors, Warnings: plan.Summary.Warnings,
		},
		PlanHash: plan.Hash,
	}
	if plan.Delimiter != 0 {
		preview.Delimiter = string(plan.Delimiter)
	}
	for i, row := range plan.Rows {
		changes := make([]PeopleImportChange, len(row.Changes))
		for j, change := range row.Changes {
			changes[j] = PeopleImportChange{Field: PeopleImportField(change.Field), From: change.From, To: change.To}
		}
		preview.Rows[i] = PeopleImportRow{
			Line: row.Line, Email: row.Email, Name: row.Name, Action: PeopleImportRowAction(row.Action), Changes: changes,
			Problems: toImportIssues(row.Problems), Warnings: toImportIssues(row.Warnings),
		}
	}
	return preview
}

func toImportIssues(issues []peopleimport.Issue) []PeopleImportIssue {
	list := make([]PeopleImportIssue, len(issues))
	for i, issue := range issues {
		list[i] = PeopleImportIssue{Code: PeopleImportIssueCode(issue.Code)}
		if issue.Field != "" {
			list[i].Field = new(PeopleImportField(issue.Field))
		}
		if issue.Value != "" {
			list[i].Value = new(issue.Value)
		}
		if len(issue.Lines) > 0 {
			list[i].Lines = new(slices.Clone(issue.Lines))
		}
		if issue.Count != 0 {
			list[i].Count = new(issue.Count)
		}
	}
	return list
}
