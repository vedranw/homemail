# Commands

Messages are addressed by the **id** that `list` shows, not by the IMAP UID.
Running `homemail` without arguments is the same as `list`. With Docker,
put `docker compose exec homemail /homemail` in front of a command.

| Command | What it does |
| --- | --- |
| `list` | Shows the 20 newest messages of INBOX from the local copy |
| `show <id>` | Shows one message: headers, text and attachment list |
| `search <words>` | Finds messages of every account in the local copy |
| `sync` | Downloads new mail of every mailbox, copies flag changes and removes mail that is gone from the server; then the same for the [calendars](#calendar) |
| `calendar` | Shows the events of the next days from the local copy |
| `read <id>...` | Marks messages as read |
| `unread <id>...` | Marks messages as not read |
| `star <id>...` | Stars messages |
| `unstar <id>...` | Removes the star |
| `mailboxes` | Lists the mailboxes on the server with their attributes |
| `move <id> <mailbox>` | Moves a message to another mailbox |
| `delete <id>...` | Moves messages to the Trash mailbox |
| `send` | Sends a new message |
| `reply <id>` | Answers a message |
| `migrate` | Applies database migrations (they also run by themselves) |
| `serve` | Starts the web interface and the [HTTP API](api.md) |
| `users` | Lists who may log in to the web interface |
| `passwd <username>` | Sets the password for logging in to the web interface, creating the user if needed |
| `accounts` | Lists the mail accounts |
| `add-account <address>` | Adds another mail account |
| `remove-account <address>` | Removes an added account and its local copy of the mail |
| `version` | Prints the version of the program; needs no settings |

## list

```
$ homemail list
      4 N   2026-10-22 21:26  me@example.com  Hello
      2     2026-08-25 13:16  Shop <orders@shop.example>  Order confirmation
```

The first column is the id. `N` means not read yet and `*` means starred.
Run `sync` first; `list` and `show` never contact the mail server. `list`
shows the first account; `--account <address>` shows another.

## calendar

```
$ homemail calendar --days 14
2026-12-21  09:00-09:30  Standup  [Jane Doe]
2026-12-24 to 2026-12-26  Holidays  [Family]
2026-12-28  all day      Car service  @ Main Street 1  [Jane Doe]
```

The events of every account from today on, for 7 days or as many as `--days`
says, in the time zone of the computer. Like `list` it reads the local copy:
run `sync` first. Calendars come with Gmail accounts, whose app password
opens them too; see [How it works](how-it-works.md#calendars). The command
only shows events; make and change them in the web interface.

## search

```
$ homemail search invoice from:shop is:unread
   1287 *    2026-11-03  Shop <news@shop.example>  Your invoice for November  [INBOX]
```

Searches the mail stored here, of every account, newest first; it does not
ask the mail server, so it answers at once. Every word must be found, in the
subject, the sender, the recipients or the text, as a word or the start of
one, without regard to case or accents: `cafe` finds "Café", `munchen`
finds "München". A message in two mailboxes, such as Gmail's INBOX and All
Mail, comes once. As in Gmail, Trash and Spam are searched only when asked
for with `in:trash` or `in:spam`. Operators narrow it:

| Operator | Finds |
| --- | --- |
| `"two words"` | the words next to each other |
| `-word` | messages without the word |
| `from:john`, `to:jane`, `subject:offer` | the word in the sender, the recipients (Cc too) or the subject; `from:"John Doe"` for more words |
| `has:attachment` | messages with an attachment |
| `is:unread`, `is:read`, `is:starred` | by their flags |
| `in:inbox`, `in:sent`, `in:spam`, `in:trash`, `in:all`, `in:Work` | in one mailbox: by what it is for, whatever the server calls it, or by name |
| `after:2026-10-01`, `before:2026-11-01` | sent on or after, or before, a day |

The web interface can also search the mail servers for older mail that was
never downloaded; see [How it works](how-it-works.md#search).

## sync

```
$ homemail sync
me@gmail.com: 1 new, 2 updated, 0 removed
john.doe@icloud.com: 0 new, 0 updated, 0 removed
```

Every account is synced, the one in `.env` first.

- **new**: messages downloaded. The first sync of a mailbox takes only the
  newest `SYNC_INITIAL_LIMIT` messages (default 50); later ones take everything
  newer than the last message stored. Older mail comes when the list in the
  web interface is scrolled to the end of what is stored.
- **updated**: stored messages whose flags (read, starred) changed on the server.
- **removed**: stored messages that were deleted or moved away on the server.

An interrupted sync (Ctrl+C, lost connection) continues where it stopped.
`serve` syncs by itself, so with the server running this command is rarely
needed; see [How it works](how-it-works.md#the-local-copy-and-sync).

## read, unread, star, unstar, delete

These take one or more ids:

```
homemail read 3
homemail star 3 5 8
homemail delete 7
```

`delete` moves the message to the mailbox the server marks as Trash and does
not erase anything; the server empties Trash on its own schedule. With Gmail
this is also the only real delete over IMAP. Deleting for good is done in
the web interface, in Trash and Spam.

## move and mailboxes

```
$ homemail mailboxes
INBOX                            \HasNoChildren
[Gmail]/All Mail                 \All \HasNoChildren
[Gmail]/Trash                    \HasNoChildren \Trash
$ homemail move 3 "[Gmail]/All Mail"
```

Put mailbox names that contain spaces or brackets in quotes. After a move the
message is gone from the old mailbox at once; in the new one it appears with
that mailbox's next sync, under a new UID the server gives it there.
A name the server does not have, or a parent that cannot hold messages (such
as `[Gmail]`), is refused before anything is changed. `mailboxes` shows the
first account; `--account <address>` shows another.

Before any change the program checks that the mailbox was not renumbered on the
server since the last sync (`UIDVALIDITY`). If it was, nothing is changed and
you are asked to run `sync` first. The commands that change mail find the
account of each message themselves.

## send

```
homemail send --to "a@example.com, John Doe <john.doe@example.org>" --subject "Hello" --body "Text"
echo "Text from a pipe" | homemail send --to a@example.com --subject "Hello"
homemail send --to a@example.com --bcc boss@example.com --subject "Offer" --body "Attached." \
  --attach offer.pdf --attach photos/site.jpg
```

| Option | Meaning |
| --- | --- |
| `--to` | Recipients, comma-separated (required) |
| `--cc` | Carbon-copy recipients, comma-separated |
| `--bcc` | Blind-copy recipients: they get the message, but it does not name them, so nobody else sees that they did |
| `--subject` | Subject (required) |
| `--body` | Message text; without it the text is read from standard input |
| `--attach` | A file to send with it; repeat for more, at most 25 MB together |
| `--from` | The address of the account to send from; without it, the first |
| `--dry-run` | Print the finished message instead of sending it |

Use `--dry-run` first to see exactly what would be sent. The type of a file
comes from its extension, or else from its first bytes. After sending, a
copy goes into the account's Sent mailbox (`saved a copy in Sent`), except
for Gmail, which keeps one by itself; the setting is on the account's card
on the Accounts page. If the copy fails, a warning goes to standard error
and the command still succeeds: the message is out, and running it again
would send it twice.

## reply

```
homemail reply 4 --body "Thanks, see you there."
homemail reply 4 --all --dry-run
homemail reply 4 --body "Signed." --attach contract.pdf
```

| Option | Meaning |
| --- | --- |
| `--all` | Also write to the other recipients of the original |
| `--body` | Your answer; without it the text is read from standard input |
| `--attach` | A file to send with it; repeat for more, at most 25 MB together |
| `--dry-run` | Print the finished message instead of sending it |

The answer goes out from the account the message came to, to the `Reply-To`
address if the message has one, otherwise to the sender. It gets `Re:` in the
subject, quotes the original, and carries `In-Reply-To` and `References` so
mail clients show it in the same thread.

## serve

```
$ homemail serve
time=... level=INFO msg=listening url=http://127.0.0.1:8080
```

Starts the [web interface](web-interface.md) and the [HTTP API](api.md) on
`HTTP_ADDR`, syncs every account on a timer and watches for new mail. Runs
until Ctrl+C. While working on the interface, start it with `WEB_DIR=web` to
read the files from disk: a change then shows on the next reload, without a
new build.

## passwd

```
$ homemail passwd john
New password:
Repeat it:
user john created; they can log in now
```

On a terminal it asks twice and shows nothing while you type; from a pipe it
reads one line (`echo "..." | homemail passwd john`). Passwords must be at
least 10 characters. They are stored only as argon2id hashes, in the
database, never in a file. Usernames are case-insensitive. Changing a
password logs that user out on every device. The first user is the admin;
it can also be made in the browser, with the setup code from the server's
log; see [The first user](setup.md#the-first-user). The admin adds the
others in the web interface (see [More users](setup.md#more-users)), but
`passwd` makes one too, and sets a password a user forgot.

## users

```
$ homemail users
ID  USERNAME  ADMIN  ACCOUNTS  CREATED     PASSWORD
1   jane      yes    2         2026-11-17  own
2   john             1         2026-12-06  to be changed
```

`to be changed` is a temporary password from the admin, not used yet.

## accounts, add-account and remove-account

Accounts are added in the web interface (the wizard, under Accounts) or
with `add-account`. One account can also be set up in `.env` instead
(`IMAP_HOST`, `IMAP_USERNAME`, `IMAP_PASSWORD`); it then comes first. To move
it into the database, take `IMAP_*` out of `.env`, restart, and add the same
address in the wizard: the mail stored for it stays. An account added in the
web interface starts syncing at once; after `add-account` on the command
line, restart `serve`.

```
$ homemail add-account john.doe@icloud.com --name Private
IMAP imap.mail.me.com:993, SMTP smtp.mail.me.com:587 starttls
Password for john.doe@icloud.com:
Logging in to both servers... ok
account 2: john.doe@icloud.com added
```

The servers are guessed from the address: common providers (Gmail, iCloud,
Yahoo, GMX, AOL, Zoho, Fastmail, ...) are known, a company domain at Google
Workspace or Microsoft 365 is recognised by its MX records, and otherwise
`imap.<domain>` and `smtp.<domain>` are tried.

| Option | Meaning |
| --- | --- |
| `--imap-host`, `--imap-port` | The IMAP server, if the guess is wrong |
| `--smtp-host`, `--smtp-port` | The SMTP server, if the guess is wrong |
| `--smtp-security` | `tls` for port 465, `starttls` for 587 |
| `--username` | The login, if it is not the address |
| `--name` | A name for the account, such as Work |
| `--user` | Whose account it is; without it, the admin's. Only they see it |

Before anything is stored, it logs in to both servers; a wrong password or
server stores nothing. Gmail, iCloud and Yahoo need an app password. Outlook
and Hotmail accounts mostly refuse passwords altogether and need OAuth, which
this program cannot do yet.

The password is kept in the database encrypted with the secret key, made the
first time it is needed (see [The secret key](setup.md#the-secret-key));
without the key the added accounts cannot log in, and if it is lost, remove
and add them again. `remove-account` deletes only what is stored here; nothing
changes on the mail server. The `.env` account is removed by taking it out
of `.env`.
