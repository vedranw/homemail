# Development

How to run it without Docker is in [Setting it up](setup.md#without-docker-for-development).

## How it is organised

```
cmd/homemail/   command line: parses arguments and wires the packages together
internal/
  api/            HTTP API (Gin): routes, JSON answers
  config/         settings from the environment
  imap/           IMAP client: select, fetch, flags, move
  mail/           parses raw messages (MIME, encodings, attachments)
  store/          Postgres access and migrations
  syncer/         copies a mailbox into the database
  caldav/         CalDAV client: lists calendars, what changed in them, reads and writes events
  calendar/       reads and edits events (time zones, repeats), copies calendars into the database
  auth/           passwords, session tokens and the setup code for the first user
  accounts/       adds mail accounts: guesses servers, checks the login
  secret/         encrypts the passwords of added accounts
  stats/          counts the mail of the last days for the start page
  search/         reads what is typed into a search: words and operators
  actions/        changes messages on the server, then in the database
  compose/        builds outgoing messages and replies
  sender/         delivers messages through SMTP
  push/           Web Push: encrypts and signs notifications for browsers
  notify/         decides which new mail to announce, and to whom
  version/        which version of the program this is
migrations/       SQL schema, embedded in the binary
web/              browser interface (HTML, CSS, JavaScript, the app's manifest,
                  service worker and icons), embedded in the binary
tools/icons/      draws the app's icons
tools/demo/       made-up mail, and the pictures of it in the README
docs/             this documentation
```

## Checks

Run before every commit:

```
gofmt -l .
go vet ./...
go build ./...
go test ./...
```

GitHub Actions runs the same checks on every push to `main` and on every pull
request (`.github/workflows/ci.yml`): gofmt, go vet, the tests with the race
detector against a throwaway Postgres, the JavaScript syntax, known
vulnerabilities in Go and the modules (`govulncheck`), secrets anywhere in
the history (`gitleaks`, with the exceptions in `.gitleaks.toml`), and the
Docker build.
It also runs once a week on its own, since a vulnerability can be found in
code that did not change; the fix is then usually a newer Go or module
version (`go get go@<version>`, `go get -u ./...`, and the `golang` image in
the Dockerfile). The actions it uses are pinned to a commit, so the code they
run cannot change behind the project's back.

## Tests

The tests in `internal/store` need a real Postgres. They run against the
database named in `TEST_DATABASE_URL` and are skipped when it is not set. The
database name **must end in `_test`**, because the tests empty its tables and
refuse to run against anything else. Create it once:

```
docker compose exec postgres sh -c 'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -c "CREATE DATABASE homemail_test"'
```

The parser tests in `internal/mail` compare against golden files. After an
intended change of the parser, rewrite them with
`go test ./internal/mail -run Golden -update` and review the diff before
committing.

## The web interface

Start the server with `WEB_DIR=web` to read `web/` from disk instead of the
copy built into the binary: a change then shows on the next reload, without a
new build. There is no build step; the Content-Security-Policy forbids inline
scripts and styles, so they go in `app.js` and `app.css`.

### Languages

Every text of the interface has a key, and each language has its texts in
`web/i18n/<code>.json`. `app.js` asks for a text with `t("msg.reply")`, or
`t("list.unread", { n: 3 })` for one with placeholders; in `index.html` an
element names its key with `data-i18n` (its text), `data-i18n-placeholder`,
`data-i18n-title` or `data-i18n-label` (its `aria-label`). A text that
depends on a number has a form per plural category, `{"one": "...",
"other": "..."}`, and the browser's `Intl.PluralRules` picks one. English is
complete and the fallback: a key another language lacks shows in English.

Errors from the API that a person may see carry a code
(`abortWithCode` in `internal/api`), and the interface shows `error.<code>`
for it; an error without a code shows the API's English. The service worker
words the notifications of new mail itself, from the same files: the page
leaves the chosen language for it in the `mail-settings` cache, since a
worker cannot read `localStorage`. The steps the wizard shows for a known
provider are `provider.<id>`, one step a line; the server's English steps
in `internal/accounts` stay for the API.

A new text goes into `en.json` first, then into the others. To add a
language, add `web/i18n/<code>.json`, its code and name to `languages` and
`languageNames` in `web/i18n.js`, and a `<symbol id="flag-<code>">` to the
sprite in `index.html`. The tests in `web/i18n_test.go` check that every key
the interface and the service worker use, and every error code the API
sends, has an English text, and that every translation has the same
placeholders as English.

### Test ids

The main elements carry a `data-testid`, for tests that drive the interface
in a browser, such as Playwright's `page.getByTestId("message-row")`. A test
id stays the same in every language and through changes of the layout, so
change one only on purpose: a test elsewhere may use it.

The names are lowercase words joined by dashes, what it is after where it
is: `login-submit`, `compose-to`, `reply-send-button`, `confirm-ok-button`.
An element of `index.html` has a name of its own. The ones `app.js` draws
again and again share theirs, and a test picks one by its text or its other
attributes:

| Test id | What it is |
|---|---|
| `mailbox-item` | a mailbox in the list on the left; `data-role` is `inbox`, `sent`, `drafts`, `trash`, `junk`, … or empty |
| `mailbox-account` | an account's name above its mailboxes, which folds them |
| `message-row` | a message in the list; `data-id` is its id, the class `unread` or `open` its state |
| `attachment-item`, `attachment-link` | an attachment of the open message, and its download link |
| `file-item`, `file-remove-button` | a file to send, and its × |
| `quote-toggle` | the ••• that shows the old message under a text reply |
| `sender-search-link` | "all mail from this sender" next to From |
| `toast-notice`, `toast-warning`, `toast-error` | a toast at the bottom right; inside it `toast-text`, `toast-close-button` and `toast-progress` |
| `home-mailbox-card`, `home-add-account-button` | the cards on the start page |
| `calendar-event`, `event-edit-button`, `event-delete-button`, `event-locked`, `event-repeats` | an event in the calendar's list, the buttons in it once it is open, in place of them why it cannot be changed, and how it repeats |
| `invitation-status`, `invitation-title`, `invitation-when`, `invitation-newer`, `invitation-show-button` | in the card of an invitation above a message (`invitation`): what it is, the title, when, that the calendar has a later version, and Show in calendar |
| `event-organizer`, `guest-count`, `guest`, `guest-answer` | who organizes an event, on the card or in the calendar; the summary that opens the guests, each guest (`title` is the address) and their answer |
| `invite-answer`, `answer-accepted-button`, `answer-tentative-button`, `answer-declined-button` | Yes, Maybe and No, on the card or in an event one is invited to; the answer given has `aria-pressed="true"` |
| `event-my-answer` | Not answered or Not going, next to the title of an event one is invited to |
| `scope-dialog`, `scope-this`, `scope-following`, `scope-all`, `scope-ok-button` | the question how much of a repeating event to change or delete, and its answers |
| `account-card`, `account-remove-button`, `account-move-up-button`, `account-move-down-button`, `account-save-sent` | an account on the Accounts page; the last is its "Keep a copy of sent mail in Sent" box |
| `user-card`, `user-reset-password-button`, `user-remove-button` | a user on the Users page; `data-username` is their name |

```js
await page.getByTestId("login-username").fill("jane");
await page.getByTestId("login-password").fill("demo-password");
await page.getByTestId("login-submit").click();
await page.locator('[data-testid="mailbox-item"][data-role="inbox"]').click();
await page.getByTestId("message-row").filter({ hasText: "Lunch" }).click();
await expect(page.getByTestId("message-subject")).toHaveText("Lunch on Friday?");
```

The body of an HTML message is in a sandboxed frame, `message-body-html`,
with no test ids of its own: `page.frameLocator('[data-testid="message-body-html"]')`
reaches into it. `web/testid_test.go` checks that every name is written
this way and that one in `index.html` is on one element only. The database
`tools/demo` fills is a good one to run such tests against.

## Pictures in the README

The pictures in `docs/images` show made-up mail. `tools/demo` fills a new
database with it: two accounts, a few dozen messages, three calendars and a
month of counts for the start page. It refuses a database whose name does not end in
`_demo`, or one that has a user or an account already.

```
docker compose exec postgres sh -c 'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -c "CREATE DATABASE homemail_demo"'
DATABASE_URL=postgres://user:password@localhost:5432/homemail_demo go run ./tools/demo
```

Then start a server on it, on a port of its own. The made-up accounts point
at mail servers that do not exist, so it must not sync, and the empty
`IMAP_` settings keep the account in `.env` out of it:

```
DATABASE_URL=postgres://user:password@localhost:5432/homemail_demo \
  HTTP_ADDR=127.0.0.1:8090 SYNC_INTERVAL=0 IMAP_HOST= IMAP_USERNAME= IMAP_PASSWORD= \
  go run ./cmd/homemail serve
```

It logs that it cannot reach those servers; that is expected. To look
around, open `http://127.0.0.1:8090` and log in as `jane` with the password
`demo-password`. `tools/demo/shoot.mjs` takes the pictures: it needs Node 22
or newer and Chrome or Chromium, and writes them into `docs/images`.

```
CHROME=/path/to/chrome node tools/demo/shoot.mjs
```

To change the mail, edit `tools/demo/mail.go`, for the events
`tools/demo/calendar.go`; to fill the database again, drop it and create it
anew.

## Releases

A version has three numbers, `v0.MINOR.PATCH` while the program is young:
the middle one grows with new features or changes that need care when
updating (a setting renamed, say), the last one with fixes only. 1.0.0 is
for when the settings, the API and the database are meant to stay.

The number is chosen by hand, and GitHub does the rest. Tag the commit and
push the tag:

```
git tag -a v0.2.0 -m "v0.2.0"
git push origin v0.2.0
```

`.github/workflows/release.yml` then checks the code, builds the program
for Linux and macOS (amd64 and arm64) and Windows (amd64) with the version written in,
and publishes a release named after the tag, with every commit since the
tag before as its notes, the archives and their `SHA256SUMS`. Then it
publishes the Docker image for amd64 and arm64 on GitHub's registry:
`v0.4.1` becomes `ghcr.io/vedranw/homemail:0.4.1`, `:0.4` and `:latest`. A
tag with a dash, such as `v0.3.0-rc1`, becomes a pre-release, and its image
gets only its own tag.

The version is written into `internal/version` at build time
(`-ldflags "-X .../internal/version.Version=v0.2.0"`). Without it, as with
`go build` or `go run` in a clone, the program asks `git describe` once when
it starts: `v0.2.1` on the release itself, `v0.2.1+5 (9ab14ae)` five commits
later, with `modified` added for changes not committed. For a binary from
`go build` that is the commit it was built from, for `go run` the one
checked out. Without git it says what Go recorded, or `dev`.
`homemail version` prints it, the server logs it when it
starts, and the interface shows it at the bottom of the user menu. Docker
cannot see `.git`, so an image built here gets the version passed in:
`VERSION=$(git describe --tags) docker compose --profile app build`.
