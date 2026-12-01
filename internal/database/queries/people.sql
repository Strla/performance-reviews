-- name: CreatePerson :one
INSERT INTO people (organization_id, email, name, role)
VALUES (@organization_id, @email, @name, @role)
RETURNING *;

-- name: GetPersonByEmail :one
SELECT * FROM people
WHERE organization_id = @organization_id AND lower(email) = lower(@email);

-- name: CurrentActor :one
-- The signed-in person's ID and role, for the policy checks that come before a change.
SELECT p.id, p.role FROM people AS p WHERE p.id = current_person_id();

-- name: ListPeople :many
-- The organization's people; deactivated ones only when withDeactivated is true.
SELECT p.id, p.email, p.name, p.title, p.department_id, p.manager_id, p.role, p.status, p.deactivated_at
FROM people AS p
WHERE sqlc.arg(with_deactivated)::boolean OR p.status = 'active'
ORDER BY p.id;

-- name: GetPerson :one
SELECT p.id, p.email, p.name, p.title, p.department_id, p.manager_id, p.role, p.status, p.deactivated_at
FROM people AS p
WHERE p.id = @id;

-- name: GetPersonForUpdate :one
-- A person as they are before a change, locked until the transaction ends, so the change and its audit event
-- start from the same state.
SELECT p.id, p.email, p.name, p.title, p.department_id, p.manager_id, p.role, p.status, p.deactivated_at
FROM people AS p
WHERE p.id = @id
FOR UPDATE;

-- name: AddPerson :one
INSERT INTO people (organization_id, email, name, title, department_id, manager_id, role)
VALUES (current_organization_id(), @email, @name, sqlc.narg(title), sqlc.narg(department_id), sqlc.narg(manager_id), @role)
RETURNING id, email, name, title, department_id, manager_id, role, status, deactivated_at;

-- name: UpdatePerson :one
UPDATE people
SET email = @email, name = @name, title = sqlc.narg(title), department_id = sqlc.narg(department_id),
    manager_id = sqlc.narg(manager_id), role = @role, updated_at = now()
WHERE id = @id
RETURNING id, email, name, title, department_id, manager_id, role, status, deactivated_at;

-- name: MoveDirectReports :many
-- Gives the active direct reports of a person a new manager, or none, and returns who moved.
UPDATE people
SET manager_id = sqlc.narg(new_manager_id), updated_at = now()
WHERE manager_id = @manager_id AND status = 'active'
RETURNING id;

-- name: SetManager :exec
UPDATE people SET manager_id = sqlc.narg(manager_id), updated_at = now() WHERE id = @id;

-- name: DeactivatePerson :one
-- Deactivating also takes away the admin role, so reactivating someone never makes them an admin again unnoticed.
UPDATE people
SET status = 'deactivated', role = 'member', deactivated_at = now(), updated_at = now()
WHERE id = @id AND status = 'active'
RETURNING id, email, name, title, department_id, manager_id, role, status, deactivated_at;

-- name: ReactivatePerson :one
-- A reactivated person keeps their manager only if that manager is still active.
UPDATE people AS p
SET status = 'active', deactivated_at = NULL, updated_at = now(),
    manager_id = (SELECT m.id FROM people AS m WHERE m.id = p.manager_id AND m.status = 'active')
WHERE p.id = @id AND p.status = 'deactivated'
RETURNING p.id, p.email, p.name, p.title, p.department_id, p.manager_id, p.role, p.status, p.deactivated_at;

-- name: PromotePerson :one
-- Makes the active person with email an admin, and returns their previous role; the server's command line uses it,
-- as app_owner.
UPDATE people AS p
SET role = 'admin', updated_at = now()
FROM (
    SELECT b.id, b.role FROM people AS b
    WHERE lower(b.email COLLATE "C") = lower(sqlc.arg(email)::text COLLATE "C") AND b.status = 'active'
) AS before
WHERE p.id = before.id
RETURNING p.id, before.role AS previous_role;
