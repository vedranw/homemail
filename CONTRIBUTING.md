# Contributing

Thank you for wanting to help. Bug reports, ideas, translations and code are
all welcome.

- **A bug or an idea:** open an issue with one of the forms. For a security
  problem, see [SECURITY.md](SECURITY.md) instead.
- **A larger change:** open an issue first and say what you have in mind,
  so that we can agree on the way before you spend time on it.
- **A translation:** the texts of the interface are in `web/i18n/<code>.json`;
  how to add a language is in
  [Development](docs/development.md#the-web-interface). Corrections by native
  speakers of the existing ones are welcome too.

## Code

How the code is organised, how to run it and the checks to run before a
commit are in [docs/development.md](docs/development.md). In short:

- `gofmt -l .`, `go vet ./...` and `go test ./...` pass; CI runs them too,
  with a real Postgres.
- A change comes with tests for what it changes.
- Code, comments, commit messages and documentation are in English, written
  to be read by someone new to the code.
- Few dependencies: a new one needs a good reason. The web interface is
  plain HTML, CSS and JavaScript without a build step, and stays so.
- A commit message says in its first line what changes for the person using
  the program ("Skip the mailboxes in which nothing changed"), and below why
  and how, when that is not obvious.

By contributing you agree that your contribution is licensed under the
[MIT License](LICENSE), like the rest of the project.
