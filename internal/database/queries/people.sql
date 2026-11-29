-- name: CreatePerson :one
INSERT INTO people (organization_id, email, name, role)
VALUES (@organization_id, @email, @name, @role)
RETURNING *;

-- name: GetPersonByEmail :one
SELECT * FROM people
WHERE organization_id = @organization_id AND lower(email) = lower(@email);
