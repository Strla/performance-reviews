-- name: ListDepartments :many
-- The organization's departments, with how many active people are in each.
SELECT d.id, d.name, count(p.id) FILTER (WHERE p.status = 'active') AS people_count
FROM departments AS d
LEFT JOIN people AS p ON p.department_id = d.id
GROUP BY d.id
ORDER BY d.id;

-- name: GetDepartment :one
SELECT d.id, d.name FROM departments AS d WHERE d.id = @id;

-- name: AddDepartment :one
INSERT INTO departments (organization_id, name)
VALUES (current_organization_id(), @name)
RETURNING id, name;

-- name: RenameDepartment :one
UPDATE departments SET name = @name WHERE id = @id RETURNING id, name;

-- name: DeleteDepartment :execrows
DELETE FROM departments WHERE id = @id;
