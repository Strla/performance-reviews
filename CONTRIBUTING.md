# Contributing

Thank you for helping. The project is young and its shape still changes, so please open an issue to talk about a change before starting work on it, unless it is a small fix such as a typo.

## Setting up

The [Development](README.md#development) section of the README lists what to install and how to run the app, its database and the frontend. The same section lists the make targets.

## Making a change

- Run `make lint` and `make test` before opening a pull request, and `make e2e` when the change touches sign-in or a page. The database tests need Docker.
- The API is written first in `api/openapi.yaml`. After editing it, run `make generate` and commit the generated Go and TypeScript code with it.
- A database change is a new migration in `internal/database/migrations/`; never edit one that is on `main`. Queries live in `internal/database/queries/`; run `make generate` after changing either.
- Add a test for each change, and check it fails without the change.
- In the frontend, every string comes from `web/src/i18n/locales/en/translation.json` and every colour from a theme token; the [Frontend conventions](README.md#frontend-conventions) explain both. Add each new screen to the accessibility checks in `web/src/test/a11y.test.tsx`.

## Commits and pull requests

- A commit message is one plain subject line that says what the change does, such as "Add passkey sign-in to the API".
- Keep a pull request to one change, and say in its description what changed, why, and how you checked it.
- Pull requests are squash-merged once CI passes (the `ci-ok` check).

## Security issues

Report them privately, as [SECURITY.md](SECURITY.md) explains, never in a public issue or pull request.

## Licence and contributor agreement

The project is licensed under [AGPL-3.0-only](LICENSE). Outside contributions will need a Contributor License Agreement: you keep the copyright in your contribution and give the project a licence to use it, including the right to license it to others on other terms. A check that asks for the agreement will be in place before the first outside pull request is merged; until then, outside pull requests cannot be merged.
