# HomeMail

[![CI](https://github.com/vedranw/homemail/actions/workflows/ci.yml/badge.svg)](https://github.com/vedranw/homemail/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/vedranw/homemail)](https://github.com/vedranw/homemail/releases/latest)
[![Go 1.27](https://img.shields.io/badge/Go-1.27-green?logo=go&logoColor=white)](go.mod)
[![License: MIT](https://img.shields.io/badge/license-MIT-green)](LICENSE)

Fast webmail for any IMAP account, on your own server. Written in Go.

HomeMail keeps a copy of your mail in Postgres and syncs it in the
background, so on any device (your computer, or your phone through Tailscale
or your own domain) the list and the messages open at once, and search
answers as you type. It is a web interface, a command line and an HTTP API
over the same code.

![The inbox with a message open: mailboxes of two accounts on the left, the list in the middle, the message on the right](docs/images/mail.png)

## The idea

Most webmail asks the mail server on every click, and an IMAP server such as
Gmail's takes from 150 to 700 milliseconds for each command. HomeMail asks
the mail server in the background instead and answers you from its own copy.

- **Speed from the local copy.** Listing, reading and searching never wait
  for the mail server. New mail arrives within seconds (IMAP IDLE) and shows
  up without a click.
- **The mail server stays the source of truth.** Every change (read, star,
  move, delete, send) goes to the server first, and the copy is updated with
  what the server reports. Nothing is lost if the copy is thrown away.
- **Simple to run and to change.** One Go binary and Postgres, one Docker
  command. The web interface is plain HTML, CSS and JavaScript without a
  build step: open `web/app.js`, change it, reload. The code favours being
  readable over being clever, and uses few dependencies.
- **What a local copy makes possible.** Instant full-text search, several
  accounts in one place, a dashboard of what arrives, and an API for your own
  scripts.

## Features

- **Web interface** for computer and phone, installable as an app, in light
  or dark colours, in English, German, French, Spanish or Croatian. Mailboxes
  as a small tree (Starred and Important under Inbox, Sent and Drafts under
  Outgoing mail), a list that loads older mail as you scroll, safe display
  of HTML mail.
- **Several accounts**: Gmail, iCloud, Yahoo, Fastmail, GMX, your company's
  server, any IMAP account. A wizard finds the servers from the address and
  explains app passwords where a provider wants one.
- **Several users**, each with their own mail: the admin adds them, each
  gets a temporary password and chooses their own at the first login.
- **Search** across all your accounts, without regard to case or accents
  (`cafe` finds "Café"), everywhere in a message or only in its sender,
  with Gmail's operators (`from:`, `is:unread`, `has:attachment`, `in:sent`,
  `after:`, ...). Older mail that was never downloaded is searched on the
  mail server.
- **Writing**: new message, Reply and Reply all, Cc and Bcc, files up to
  25 MB, dropped on the form or picked. What you send is kept in Sent, on
  any server: HomeMail puts the copy there itself, except where the server
  does it (Gmail).
- **Read receipts** the honest way (RFC 8098): ask for one when sending, and
  see ✓✓ when the recipient's program sends it back. When someone asks you,
  you decide. No tracking pixels.
- **Replies read easily**: the quoted conversation under a reply folds away
  behind a button.
- **Notifications of new mail** on the computer and the phone, also when the
  app is closed.
- **Organising**: read and unread, star, move, delete, spam and not spam,
  delete forever and empty Trash, for one message or many ticked at once.
  **Archive** takes mail out of the inbox without deleting it. **Labels**
  in colours, kept on the mail server (Gmail's labels, other servers'
  folders), shown on each line of the list.
- **Block a sender**, one address or a whole domain: their mail goes to Spam
  instead of the inbox, in all your accounts.
- **Updates in a click**: the admin sees when a new release is out, and on a
  home server one button installs it (backing up first, if you want).
- **Large attachments on demand**: a mail with a 17 MB video arrives in a
  second; the video is fetched when you open it.
- **Privacy and safety**: external images in mail are blocked, and tracking
  pixels stay blocked even when you show the images; HTML is sanitized and
  sandboxed, logins are rate-limited, and the passwords of mail accounts are
  encrypted in the database.
- **Calendar** beside the mail: the events of your Gmail accounts' calendars
  by day, 7 days, 30 days or year; make, change and delete events there too,
  also ones that repeat, and invite guests.
- **Invitations** in mail show the event, who comes and who does not; answer
  Yes, Maybe or No with one click.
- **Start page** with a dashboard of the last 7 or 30 days: mail from people,
  newsletters (with one-click unsubscribe), notifications and spam.
- **Command line** for everything, and a **JSON API** for your own scripts.

<p align="center">
  <img src="docs/images/dashboard.png" width="70%" alt="The start page in dark colours: the mail of the last 7 days by kind and by day, top senders, spam and newsletters">
  <img src="docs/images/phone.png" width="20%" alt="The inbox on a phone">
</p>

<sub>The mail in the pictures is made up.</sub>

## Quick start

You need Docker with Compose. Gmail needs an
[app password](https://myaccount.google.com/apppasswords); the wizard says
what other providers need.

```bash
cp .env.example .env        # fill in POSTGRES_PASSWORD
chmod 600 .env              # .env holds secrets and is never committed
docker compose --profile app up -d
docker compose --profile app logs homemail | grep setup_code   # the one-time setup code
```

Open `http://localhost:8080` and enter the setup code with the username and
password you want: that makes your login for the web interface. The wizard
then asks for your first mail account; more are added under Accounts.

It runs the image of the newest release, for amd64 and arm64. To run it on
a machine at home for every device there, see
[On a home server](docs/setup.md#on-a-home-server); to use it from your
phone anywhere, [Reaching it from your phone](docs/setup.md#reaching-it-from-your-phone).

## Without Docker

For development, Postgres runs in Docker and the program with Go 1.27 or
newer:

```bash
docker compose up -d                     # only Postgres, on 127.0.0.1:5432
WEB_DIR=web go run ./cmd/homemail serve  # reads web/ from disk: edit, then reload
```

The setup code for the first user is in the server's output.

## Command line

Everything the web interface does also works from the terminal. With Docker,
put `docker compose exec homemail /homemail` in front; while developing,
`go run ./cmd/homemail`.

```bash
homemail sync                                # fetch new mail of every account
homemail list                                # the newest messages in INBOX, with their ids
homemail show 42                             # read one
homemail search invoice from:shop is:unread  # search every account
homemail read 42 43                          # also: unread, star, unstar
homemail move 42 "[Gmail]/All Mail"          # mailboxes lists where to
homemail delete 42                           # to Trash
homemail send --to john.doe@example.org --subject "Offer" --body "Attached." --attach offer.pdf
homemail reply 42 --all --body "Thanks, see you there."
homemail add-account john.doe@icloud.com     # accounts, remove-account
homemail users                               # who may log in; passwd sets a password
homemail serve                               # the web interface on http://localhost:8080
```

Every command and option is in [Commands](docs/commands.md).

## Documentation

- [Setting it up](docs/setup.md): Docker, a home server, development,
  reaching it from your phone, every setting
- [The web interface](docs/web-interface.md): how to use it
- [Commands](docs/commands.md): the command line
- [HTTP API](docs/api.md): every route, with curl examples
- [How it works](docs/how-it-works.md): sync, search, sending, safety of
  HTML mail, logins and users
- [Development](docs/development.md): how the code is organised, checks,
  tests and releases
- [Contributing](CONTRIBUTING.md): issues, translations and code
- [Security](SECURITY.md): how to report a vulnerability privately

## Limitations

- Messages are sent as plain text: files can be attached, but there is no
  formatting (HTML) and no pictures inside the text.
- Outlook and Hotmail accounts need OAuth, which is not done yet.
- Calendars come with Gmail accounts only. Reminders of events are not shown
  yet.
- The command line's `list` shows INBOX only; the web interface shows every
  mailbox.
- IMAP needs implicit TLS (port 993); SMTP does both TLS (465) and STARTTLS
  (587).
- Some behaviour (the Trash mailbox) follows Gmail; other providers may need
  extra handling.

## Versions

Every version is a release on GitHub, with the program for Linux, macOS and
Windows to download and the list of what changed. `homemail version`, and
the bottom of the user menu in the web interface, say which one runs.

HomeMail started as a private project, called mail-client, and was made
public in December 2026; its history here starts then.

## License

MIT, see [LICENSE](LICENSE).
