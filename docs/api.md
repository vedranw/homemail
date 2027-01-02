# HTTP API

`homemail serve` starts the web interface and, under `/api/`, the JSON API
it is built on. Everything the interface does can be done with these routes,
from curl or your own scripts.

```
$ homemail serve
time=... level=INFO msg=listening url=http://127.0.0.1:8080
$ curl -s localhost:8080/api/health
{"status":"ok"}
```

Runs until Ctrl+C; requests that are still running get up to 10 seconds to
finish. Every request is logged to standard error. Errors are JSON as well,
e.g. `{"error":"not found"}` with status 404. An error a person may see in
the interface also has a `code`, and what else it says in `params`:

```
{"error":"too many failed logins; try again in 12 minutes","code":"too_many_logins","params":{"n":12}}
```

The interface shows its own text for the code (`error.<code>` in
`web/i18n/`), in the reader's language; `error` stays English, for scripts.

## Logging in

Every route except `/api/health`, `/api/login`, `/api/logout` and
`/api/setup` needs a login: without a valid session cookie it answers 401.
The first user is made in the browser with the setup code from the server's
log (see [The first user](setup.md#the-first-user)), or with
`homemail passwd`. From the command line, log in with curl and keep the
cookie:

```
curl -c cookies.txt --json '{"username":"john","password":"..."}' localhost:8080/api/login
curl -b cookies.txt localhost:8080/api/mailboxes
```

How sessions and failed logins are handled is described in
[How it works](how-it-works.md#login-and-sessions).

## Routes

Each user sees only their own accounts, and what is in them: another
user's account, mailbox or message answers 404, as if it did not exist.
Routes about one account (the mailbox list, sync, the dashboard, the
server's mailboxes) take `?account=<id>`; without it they mean the user's
first account. Mailboxes and messages have ids of their own, so their
routes find the account by themselves, and a reply goes out from the
account the message came to.

A login with a temporary password, which an admin made, gets 403 with
code `password_change_required` from every route but `GET /api/me` and
`PUT /api/me/password`, until the user has chosen their own.

| Route | What it returns |
| --- | --- |
| `GET /api/health` | `{"status":"ok"}`, or status 503 if the database does not answer (no login needed) |
| `POST /api/login` | `{"username": "...", "password": "..."}`; sets the session cookie (no login needed) |
| `POST /api/logout` | Ends this browser's session |
| `GET /api/setup` | `{"needed": true}` while there is no user and the server has a setup code (no login needed) |
| `POST /api/setup` | `{"code": "...", "username": "...", "password": "..."}`: creates the first user and sets the session cookie, like a login. 401 for a wrong code (counted like a failed login, 429 past the limit), 400 for a bad username or password, 409 once there is a user (no login needed) |
| `POST /api/logout/everywhere` | Ends every session of the user, on every device |
| `GET /api/me` | `{"username": "...", "version": "v0.2.0", "admin": false, "must_change_password": false}`: whoever is logged in, whether they are an admin and must choose a password first, and the version of the server. Login and setup answer the same |
| `PUT /api/me/password` | Sets the user's own password: `{"current": "...", "new": "..."}`; `current` is not needed after a login with a temporary password. 403 with code `wrong_password` for a wrong one (counted like a failed login), 400 for a new one that is too short or the same. Ends the user's other logins; answers like `GET /api/me` |
| `GET /api/update` | For an admin: `current`, the version running; `latest` (`version`, `url`, `published_at`), the newest release on GitHub, asked at most once a day, or now with `?fresh=1`, with `checked_at` and `newer`; `check` false with `UPDATE_CHECK=false`; `updater`, the machine's updater: `installed`, and its `state` (`ready`, `running`, `done`, `failed`, `current`), `step` (`pull`, `backup`, `restart`), `version`, `error` and `at` |
| `POST /api/update` | For an admin: asks the machine's updater to install the newest release; 202 at once, then HomeMail restarts and `GET /api/update` says how far it got. 409 with `up_to_date`, `update_running` or `updater_not_installed` |
| `GET /api/users` | Admin only (else 403, `not_admin`): every user with `id`, `username`, `admin`, `must_change_password`, how many `accounts` and `created_at` |
| `POST /api/users` | Admin only: adds a user, `{"username": "..."}`. Answers 201 with `{"user": {...}, "password": "k7qm-x2rf-9tpw-h4nd"}`, a temporary password the server says only this once; 409 if the name is taken |
| `POST /api/users/:id/password` | Admin only: a new temporary password for the user, who is logged out everywhere; answers like `POST /api/users`. 409 for one's own user |
| `DELETE /api/users/:id` | Admin only: removes the user, their logins, accounts and the mail stored of them; nothing changes on the mail servers. 409 for one's own user |
| `GET /api/accounts` | The user's mail accounts in the order chosen for them (until one is chosen, the `.env` one first, then the others oldest first), with `from_config`, their servers and `save_sent`; never a password |
| `GET /api/accounts/guess?email=...` | Where the mail of an address probably is (`servers`: `imap_host`, `smtp_host`, ports and `smtp_security`) and who runs it (`provider`: `name`, whether it needs an `app_password`, the `steps` to one and a `help_url`, or `unsupported`) |
| `POST /api/accounts` | Adds an account: `{"email": "...", "password": "...", "name": "Work"}`, servers optional (`imap_host`, `imap_port`, `smtp_host`, `smtp_port`, `smtp_security`, `username`). Logs in to both servers first, at once: if one fails, 422 with how each went, `{"imap": {"ok": false, "problem": "password", "message": "..."}, "smtp": {"ok": true, ...}}`, where `problem` is `password`, `unreachable`, `security` or `other`; 409 if the address is there already, 503 without a secret key (the server could not make one). Answers 201 and starts syncing it at once |
| `PATCH /api/accounts/:id` | Changes a setting of the account: `{"save_sent": false}`, whether a copy of what is sent goes into its Sent mailbox (see [Sending](#sending)); answers with the account as `GET /api/accounts` lists it |
| `DELETE /api/accounts/:id` | Removes an added account and its local copy of the mail; nothing changes on the mail server. 409 for the `.env` account |
| `PUT /api/accounts/order` | Puts the accounts in an order, for every device and the next start: `{"ids": [3, 1]}`, the first first. Every account of the user must be named once (the other users' keep their order), or 409 with code `bad_order` (one was added or removed meanwhile). Answers with the list as `GET /api/accounts` does |
| `GET /api/mailboxes` | The synced mailboxes with `total` and `unread` message counts, `last_synced_at` (`null` if never synced), `history_complete` (every message is stored) and, for a label, its `color` (`""` for none) |
| `POST /api/mailboxes` | Makes a label on the mail server (with Gmail a label, elsewhere a folder): `{"name": "Travel", "color": "teal"}`, `color` optional, one of `red`, `orange`, `yellow`, `green`, `teal`, `blue`, `purple`, `pink`, `gray` or `""`; `?account=<id>` for another account than the first. Answers 201 with it, as `GET /api/mailboxes` lists it. 400 with code `invalid_label_name` (empty, too long, an empty level such as `Work//Old`, or the server's own such as `INBOX`), 409 with `label_exists` (also for the same name in other letter case) |
| `PATCH /api/mailboxes/:id` | Renames a label on the mail server, the labels below it too (`{"name": "Jobs"}`), or gives it a colour (`{"color": "red"}`, kept only here); answers with it. 409 with `not_a_label` for Inbox, Sent, Spam and the like |
| `DELETE /api/mailboxes/:id` | Deletes a label on the mail server and here; answers 204. With Gmail its messages stay in All Mail and their other labels; other servers delete the messages in the folder with it. 409 with `has_sublabels` while labels are below it |
| `GET /api/search?q=...` | The stored messages that match, newest first, in pages like a mailbox's list (`limit`, `cursor`); of all the user's accounts, or one with `account`. Each has its `mailbox`, `role`, `account` and `labels`, its `subject_marked` and a `snippet` of its text as pieces `{"text": "...", "hit": true}` with the words found marked. The operators are those of the [`search` command](commands.md#search) |
| `POST /api/search/server?q=...` | Searches the mail servers (of all the user's accounts, or one with `account`) for older messages that match and stores up to 50 of them; answers `{"stored": 11, "more": false}`. GET /api/search finds them afterwards |
| `GET /api/mailboxes/:id/messages` | One page of message summaries, newest first, with `next_cursor` and `end_cursor`; `outgoing` marks mail from your own address, `read_receipt` mail of yours a read receipt came back for, `labels` the ids of the labels each has. With `?archived=1`, for All Mail only, only the archived messages: those in no inbox, Sent, Drafts, Spam or Trash (Gmail's archived mail). With `?outgoing=1`, for Sent only, the messages of Drafts too, in one list |
| `POST /api/mailboxes/:id/older` | Fetches the 50 messages before the oldest one stored from the mail server; answers `{"stored": 50, "complete": false}` |
| `GET /api/messages/:id` | One message: headers, `text_body`, `has_html` and the attachment list; `trackers`, how many tracking pixels its HTML has (they never load); `quote`, where the quoted older message starts in `text_body` (`line`) and whether it shows `open`; `receipt`, with `requested` and `read_by` (`reader`, `read_at`) for mail of yours that asked for read receipts, or `ask`, the address a receipt would go to, when the sender asks for one and it is not answered yet; `labels`, the ids of the labels it has; `sender_domain`, the domain to block for everyone where the sender is, absent if it cannot be blocked; `invitation`, the event the message brings, absent if none (see [Invitations](#invitations)) |
| `GET /api/messages/:id/html` | The message's HTML as a page of its own, made safe (see [How it works](how-it-works.md#html-from-a-mail)); `?images=1` loads external images |
| `GET /api/messages/:id/attachments/:index` | The content of one attachment; `index` is the one the message's attachment list shows. One with `on_server: true` is fetched from the mail server first |
| `PATCH /api/messages/:id` | Marks read or starred, e.g. `{"seen": true}` or `{"starred": false}`; answers with the message |
| `PATCH /api/messages/:id/labels` | Gives the message labels and takes others away, by their ids: `{"add": [12], "remove": [15]}`. Adding copies it into the label on the mail server, taking away deletes that copy; with Gmail it stays one message. Answers `{"labels": [12], "gone": false}`, `gone` being `true` when the message was asked for in a label it lost (it lives on in its other mailboxes). 400 with `no_such_mailbox` for an unknown label, 409 with `not_a_label` for Inbox, Spam and the like, and, on servers other than Gmail, with `last_copy` when the label holds the only copy outside Trash and Spam |
| `POST /api/messages/:id/archive` | Takes the message out of the inbox: to the mailbox the server marks `\Archive`, or else All Mail (`\All`, Gmail: only the Inbox label goes), or else one named `Archive`, made if missing. The message may be a copy of it in another mailbox, Starred for example: the copy in the inbox moves. Answers like a move, `{"id": 5, "mailbox": "[Gmail]/All Mail"}`; 409 `not_in_inbox` if it is in no inbox |
| `POST /api/messages/:id/move` | Moves the message, e.g. `{"mailbox": "[Gmail]/All Mail"}`; answers `{"id": 5, "mailbox": "..."}` |
| `DELETE /api/messages/:id` | Moves the message to Trash; answers like a move. With `?forever=1`, a message in Trash or Spam is deleted for good on the mail server instead (204); 409 elsewhere |
| `POST /api/messages/batch` | Does the same to several messages at once, up to 200, of any of the user's accounts: `{"ids": [5, 8, 9], "action": "read"}`, the action one of `read`, `unread`, `star`, `unstar`, `move` (with `"mailbox": "..."`), `archive`, `delete` (to Trash), `delete_forever` (in Trash or Spam), `spam` and `labels` (with `add` and `remove`, as above). It takes one command per mailbox to the mail server, and a message that cannot be changed does not stop the others: always 200, `{"done": [{"id": 5}], "failed": [{"id": 8, "code": "message_gone", "error": "..."}]}`, the codes those of the routes for one message. For `labels` each done message has its `labels` and `gone`. 400 for an unknown action, a move without a mailbox or more than 200 ids |
| `POST /api/mailboxes/:id/empty` | Deletes every message of Trash or Spam for good on the mail server, also those not stored; answers `{"deleted": 12}`; 409 for other mailboxes |
| `GET /api/blocked` | The senders the user blocked: `{"blocked": [{"id": 3, "sender": "spam@example.com", "created_at": "..."}]}` |
| `POST /api/blocked` | Blocks a sender, for all of the user's accounts: `{"sender": "spam@example.com"}`, or a domain (`"example.com"`), which stands for the domains below it too. Their mail goes to Spam as it comes into the inbox (see [How it works](how-it-works.md#blocked-senders)). With `"move": true` what the inboxes hold of it goes there now; answers with the entry and how many messages `moved` and `failed`. Blocking one twice changes nothing. 400 with `invalid_sender`, `shared_domain` (such as `gmail.com`, or `privaterelay.appleid.com`, a relay of many senders' mail) or `own_address` |
| `DELETE /api/blocked/:id` | Unblocks the sender; answers 204. What went to Spam stays there |
| `GET /api/calendars` | The calendars of the user's accounts: `{"calendars": [{"id": 1, "account": 1, "name": "Jane Doe", "color": "#9fe1e7", "read_only": false, "synced_at": "..."}]}` |
| `GET /api/calendar/events` | What takes place from the day `from` up to the day `to`, which is not included (`?from=2026-12-01&to=2027-01-01`, a year at most), in the time zone `tz` (default `UTC`), every repeat by itself: `{"events": [{"event": 5, "calendar": 1, "title": "Standup", "description": "", "location": "", "start": "2026-12-21T09:00:00+01:00", "end": "2026-12-21T09:30:00+01:00", "all_day": false, "repeats": true, "repeat": {"freq": "weekly", "interval": 1, "days": ["MO"], "until": "2027-06-30"}, "occurrence": "20261221T090000", "guests": false, "tentative": false, "organizer": null, "attendees": [], "role": "", "version": "\"63f1\""}]}`. With `all_day` the two are dates, `end` the day after the last. `repeat` is how it repeats, `null` if it does not: `freq` is `daily`, `weekly`, `monthly`, `yearly`, or `other` for a rule that cannot be said this way; `until` is the last day it may take place, or `count` how many times it does. `occurrence` names the one among the repeats. `guests` says that others are invited, or the user is: then `organizer` is who invites (`name`, `email`), `attendees` who is asked, each with an `answer` (`needs-action`, `accepted`, `tentative`, `declined` or `delegated`; none for a room), the organizer among them if the server writes it so, as Google does; `role` is the user's, `organizer` or `guest`, and `answer` theirs as a guest. The description may hold HTML, written by anyone: show it as text |
| `POST /api/calendar/events` | Puts a new event into a calendar, on the calendar server too: `{"calendar": 1, "title": "Dentist", "description": "...", "location": "...", "start": "2026-12-21T09:00:00+01:00", "end": "2026-12-21T10:00:00+01:00", "all_day": false, "tz": "Europe/Zagreb"}`, times as above, `tz` the zone the event is to be in (default `UTC`). With `repeat`, as above, it repeats; without `days`, a weekly one does on the day it starts. Only `calendar`, `start` and `end` are needed. Answers 201 without a body: get the events again. 400 with `event_ends_before`, or `event_never` if the end of the repeats leaves none, 404 with `calendar_not_found`, 409 with `calendar_read_only`, 502 with `calendar_refused` (nothing was made) or `calendar_no_answer` (nobody knows) |
| `PATCH /api/calendar/events/:id` | Changes an event: any of `title`, `description` and `location`, and `start` and `end` together, with `all_day` and `tz` as above. With `version`, as `GET` gave it, the change is refused if there is a newer one. For an event that repeats, `occurrence`, as `GET` gave it, and `scope` are needed: `this`, `following` (that one and the later ones, which become an event of their own) or `all`; `start` and `end` are that occurrence's, and the others move by as much. `repeat` changes how it repeats, `{"freq": "never"}` ends that; not with `this`. Answers 204. Besides the errors above: 404 with `event_not_found`, 409 with `event_changed`, with `event_repeats` if `scope` is missing, with `event_rule` if the rule cannot be moved to another day, or with `event_guests` (only the organizer may change an event with guests) or `event_not_editable` for an event that cannot be changed here. `guests`, `[{"email": "ana@example.com", "name": "Ana"}]`, at most 200, replaces who is invited, the user not among them; `[]` invites nobody. Those still asked keep their answers. The calendar server writes to each guest about the event and every change, Google does; 400 with `invalid_guest` for one that is not an address. `POST` takes `guests` too |
| `DELETE /api/calendar/events/:id` | Deletes an event, on the calendar server too; `?version=`, `&occurrence=` and `&scope=` and the errors as above. Answers 204 |
| `POST /api/calendar/events/:id/answer` | The user's answer to an event they are invited to, in all its occurrences: `{"answer": "accepted", "version": "\"63f1\""}`, as `POST /api/messages/:id/invitation`, whose answers it gives too; 409 with `event_changed` for an old `version` |
| `GET /api/server/mailboxes` | The mailboxes on the mail server, the places a message can be moved to, each with a `role` (`inbox`, `sent`, `trash`, `all`, ...) and `selectable` |
| `POST /api/send` | Sends a new message: `{"to": "a@example.com, John Doe <john.doe@example.org>", "cc": "...", "bcc": "...", "subject": "...", "body": "..."}`; `"account": <id>` sends from another account than the first; files go in `attachments` (see [Sending](#sending)) |
| `POST /api/messages/:id/reply` | Answers a message: `{"body": "...", "all": false}`, like the `reply` command; with `attachments` the body may be empty |
| `POST /api/messages/:id/invitation` | Answers the invitation in the message: `{"answer": "accepted"}`, or `tentative` or `declined`. If the event is in one of the account's calendars, the answer goes there, and the calendar server tells the organizer; otherwise, or if that server refuses, it goes to the organizer by mail. Answers `{"sent": "calendar"}` or `{"sent": "mail"}`; 409 with `no_invitation` (nothing to answer, or it is cancelled), `not_invited` or `no_organizer`, 502 with `not_taken_by_server`, `calendar_refused` (the login) or `calendar_no_answer` (then nothing went by mail: the answer may be in the calendar) |
| `POST /api/messages/:id/receipt` | Answers a sender's request for a read receipt: `{"send": true}` sends it, `{"send": false}` declines; answers `{"sent": true}` or `false`. Either way it is not asked again; 409 with `no_receipt_request` or `receipt_answered`, 502 if the mail server did not take it (then it may be tried again) |
| `POST /api/sync` | Starts a sync of the account in the background; answers 202 at once, or 409 if one is already running |
| `GET /api/sync` | Whether a sync is running, and when the last one finished, what it changed (`last`) and whether it failed (`error`) |
| `GET /api/events` | A stream of Server-Sent Events: after every sync an `event: sync` with `{"account", "new", "updated", "removed", "failed"}`, and an `event: calendar` with `{"account", "saved", "removed"}` when events in the account's calendars changed, also by a change made here (then with 0 and 0) |
| `GET /api/push/key` | `{"key": "..."}`: the server's public key, which a browser subscribes to notifications with (`applicationServerKey`, base64url) |
| `PUT /api/push/subscription` | This browser wants notifications of new mail: the body is what `PushSubscription.toJSON()` gives (`endpoint`, `keys.p256dh`, `keys.auth`). It replaces what this login had and lasts as long as the login. With `"test": true` a notification goes out at once; if the push service refuses it, 502 with its reason, and nothing is kept. The endpoint must be `https` |
| `DELETE /api/push/subscription` | No more notifications for this browser |
| `GET /api/stats` | The dashboard: what arrived in the last `days` (default 7, at most 90), by kind, by day, by sender domain, and the newsletters; days begin at midnight in `tz` (such as `Europe/Zagreb`, default `UTC`). From what is counted so far; `complete: false` means the count does not reach that far back yet |
| `POST /api/stats/refresh` | Counts the same period on the mail server (`days`, `tz` as above), the whole of it the first time and only what is new after that; answers 204 when done |
| `POST /api/stats/unsubscribe` | Unsubscribes from the newsletter `{"newsletter": "<key>"}` (its `key` in `GET /api/stats`) the way its newest issue offers: a one-click POST to the sender (`{"how": "one_click"}`) or a mail to its address (`{"how": "mail", "to": "..."}`), both remembered as `unsubscribed_at`; for a web page it only answers `{"how": "web", "url": "..."}`. Each newsletter's `unsubscribe_by` says which it will be |

Times are in UTC. Bad parameters give status 400, an unknown mailbox or
message 404.

## Lists in pages

Message lists come in pages. `limit` sets the page size (1 to 200, default 50).
When there are more messages, the answer has a `next_cursor`; send it back as
`cursor` to get the next page. On the last page `next_cursor` is `null`.

The last page is the end of what is stored, not necessarily of the mailbox:
the first sync stores only the newest messages. While a mailbox's
`history_complete` is `false`, `POST /api/mailboxes/:id/older` fetches older
ones from the mail server; then list on with the last page's `end_cursor` as
`cursor`. That is what the web interface does when you scroll to the end.

```
curl -s 'localhost:8080/api/mailboxes/1/messages?limit=20'
curl -s 'localhost:8080/api/mailboxes/1/messages?limit=20&cursor=MjAyNi0xMC0yMlQx...'
```

## Changing mail

Routes that change mail share one connection to the mail server, kept open
between requests and used by one request at a time, so a change takes a few
hundred milliseconds. A connection that broke, or that was idle for over a
minute and no longer answers, is replaced on the next request. When the local
copy is behind the server (the message is gone, or the mailbox was
renumbered), they answer 409 and ask you to run `sync`; when the server
cannot be reached, 502.

```
curl -s -X PATCH --json '{"seen": true}' localhost:8080/api/messages/4
```

## Sending

`send` and `reply` take `"read_receipt": true` to ask for a read receipt
(see [How it works](how-it-works.md#read-receipts)), and `"dry_run": true`, like `--dry-run`: the answer then
holds the finished message in `message`, and nothing is sent. Otherwise they
answer with the recipients, the subject and the files sent, and with
`saved_in`, the mailbox a copy went into, when the account keeps one (every
account but Gmail's, which keeps it itself; `save_sent` on the account). If
the message went out but the copy failed, the answer is still 200, with
`"not_saved": true`: do not send it again. If the files are
over 25 MB together, or the mail server says the message is too large, the
answer is 413; if the server refuses it for its content (Gmail does so for
programs, also inside a `.zip`), 422; for any other refusal, 502.

```
curl -s --json '{"to": "john.doe@example.org", "subject": "Hi", "body": "Hello", "dry_run": true}' localhost:8080/api/send
```

Files go in `attachments`, each with its content in base64, the way JSON
carries bytes; `content_type` may be left empty. Such a body may be up to
36 MB, the files a third larger in base64; any other request up to 1 MB.

```
curl -s --json "{\"to\": \"john.doe@example.org\", \"subject\": \"Offer\", \"attachments\": [{\"filename\": \"offer.pdf\", \"content_type\": \"application/pdf\", \"data\": \"$(base64 -w0 offer.pdf)\"}]}" localhost:8080/api/send
```

## Invitations

`invitation` in `GET /api/messages/:id` is what the event in the message
(`text/calendar`) says:

```json
{"method": "request", "title": "Team lunch", "location": "Cafe Central", "description": "",
 "start": "2027-01-05T11:00:00Z", "end": "2027-01-05T12:00:00Z", "all_day": false,
 "repeats": false, "repeat": null, "cancelled": false,
 "organizer": {"name": "Ana", "email": "ana@example.com"},
 "guests": [{"name": "Ana", "email": "ana@example.com", "answer": "accepted"},
            {"name": "", "email": "me@example.com", "answer": "needs-action"}],
 "role": "guest", "answer": "needs-action",
 "event": {"id": 9, "calendar": 1, "version": "\"63f1\""}, "newer": false}
```

`method` is `request` (an invitation, or a change of one), `cancel`, `reply`
(a guest's answer: the guest is in `guests`), `publish` (only an event), or
another iTIP method, in lower case. Times are in UTC, or dates with
`all_day`, as in `GET /api/calendar/events`. `role` and `answer` are the
user's, as in the calendar; `event` is the same event in one of the account's
calendars, or `null`, and then `answer` is the one given there. `newer` says
that the calendar has a later version than the message.

## Sync and events

The server syncs on its own when it starts and then every `SYNC_INTERVAL`
(5 minutes by default; `0` turns it off), and `POST /api/sync` starts one in
between. A sync can take minutes, so `POST /api/sync` does not wait for it:
the `sync` event on `/api/events` says when it is done, or ask
`GET /api/sync` until `running` is `false`.

`GET /api/events` keeps the connection open and writes an event after every
sync, however it was started. The web interface listens to it and reloads the
list when a sync changed something. Try it with:

```
curl -N -b cookies.txt localhost:8080/api/events
```

## Requests from browsers

Besides the login, two checks keep web pages open in your browser away from
the API:

- Requests must name the server by IP address, as `localhost` or by a name
  in `PUBLIC_URL` in the `Host` header. Any other name is refused with 403,
  which stops DNS rebinding (a foreign site switching its name to 127.0.0.1
  to read your mail).
- Changes (`PATCH`, `POST`, `DELETE`) sent by a browser on behalf of another
  site are refused with 403 (CSRF), using Go's `http.CrossOriginProtection`.
  Their bodies must be JSON with `Content-Type: application/json`. Tools such
  as curl are not affected.
