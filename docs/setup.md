# Setting it up

## Requirements

- Docker with Compose
- Go 1.27 or newer, only to build and run it without Docker
- A mail account with IMAP and SMTP. Gmail needs 2-Step Verification and an
  [App password](https://myaccount.google.com/apppasswords); the normal
  account password does not work over IMAP. The wizard says what other
  providers need.

## With Docker

Docker runs the image of the newest release, `ghcr.io/vedranw/homemail`,
next to Postgres. In a clone of the repository:

```
cp .env.example .env                  # then fill in POSTGRES_PASSWORD
chmod 600 .env                        # .env holds secrets and is never committed
docker compose --profile app up -d    # downloads the image the first time
docker compose --profile app logs homemail | grep setup_code   # the one-time setup code
```

Then open `http://localhost:8080` and create your login, see
[The first user](#the-first-user); the wizard then asks for your first mail
account. Useful commands:

```
docker compose --profile app logs -f homemail      # follow the server's log
docker compose exec homemail /homemail list        # any command, inside the container
docker compose exec homemail /homemail version     # which version runs
docker compose --profile app pull                  # get the newest release,
docker compose --profile app up -d                 #   and run it
docker compose --profile app up -d --build         # build the image from the source here instead
docker compose --profile app down                  # stop everything (the mail stays in the volume)
```

The image is built in two stages: a Go image compiles a static binary, and
the final image holds only that binary on a minimal base without a shell
(about 40 MB), running as a non-root user. It is there for amd64 and arm64
(a Raspberry Pi 4 or 5, say). The web interface and the database
migrations are inside the binary. The server is published on `127.0.0.1`
only; to reach it from other devices, see below. `HOMEMAIL_PORT` in `.env`
picks another port than 8080. The database URL is set by
`docker-compose.yml`, so a `POSTGRES_PASSWORD` with characters such as
`@ : /` must be URL-encoded there.

## On a home server

A small machine at home that is always on (an old PC, a thin client, a
Raspberry Pi) runs the released image; nothing is built there. It needs
Docker with Compose and two files of the repository, not the whole of it:

```
mkdir ~/homemail && cd ~/homemail
curl -fsSLO https://raw.githubusercontent.com/vedranw/homemail/main/docker-compose.yml
curl -fsSL https://raw.githubusercontent.com/vedranw/homemail/main/.env.example -o .env
chmod 600 .env
openssl rand -hex 24                  # a database password, for POSTGRES_PASSWORD
```

In `.env`, besides `POSTGRES_PASSWORD`:

```
COMPOSE_PROFILES=app                  # every docker compose command includes HomeMail
HOMEMAIL_BIND=192.168.1.50            # this machine's address on the home network
```

Give the machine that address for good: most routers can reserve one for
it (a DHCP reservation). Then:

```
docker compose pull
docker compose up -d
docker compose logs homemail | grep setup_code
```

and open `http://192.168.1.50:8080` on any device at home. An IP address
is let in as it is; to use a name, such as `http://homeserver.local:8080`,
set it as `PUBLIC_URL` too. The server starts again with the machine.

Nothing here is reachable from the internet, as long as the router does
not forward the port. Note that Docker publishes it past a firewall such as
ufw: `HOMEMAIL_BIND` decides who reaches it, not ufw's rules. Inside the
home network the connection is plain HTTP, readable by anyone on the same
network, and browsers allow installing the app and notifications only over
HTTPS: for those, and for using it away from home, put
[Tailscale](#reaching-it-from-your-phone) in front of it.

**Updating** to the newest release; the database is migrated when the new
version starts:

```
docker compose pull && docker compose up -d
```

`HOMEMAIL_VERSION=0.4` in `.env` stays on 0.4 and takes only its fixes;
`0.4.1` stays on that one. An admin sees under **Updates** in the menu
(with a dot on their name while there is one) whether a newer release is
out: the server asks GitHub, at most once a day and only while an
admin uses the page (Check now asks at once), and `UPDATE_CHECK=false`
turns that off.

**The Update button** of that dialog installs it, once the machine has the
updater. HomeMail cannot replace itself from inside its container, and
the power to would be power over the whole machine; instead it leaves a
request in the folder `update/`, which it shares with the machine, and a
systemd unit there runs `update.sh` as you: it gets the new image, starts
the new version and waits until it answers, writing how far it got for the
dialog. With `UPDATE_BACKUP=true` in `.env` it first backs up the database
with a `backup.sh` of your own in the folder (the commands under Backing
up, below, say); by default it does not, as that takes a while and a
nightly backup does the same. The worst a request can do is install the
newest release.
To set it up, once, in the folder of `docker-compose.yml`:

```
curl -fsSLO https://raw.githubusercontent.com/vedranw/homemail/main/docker-compose.yml
curl -fsSLO https://raw.githubusercontent.com/vedranw/homemail/main/scripts/update.sh
curl -fsSLO https://raw.githubusercontent.com/vedranw/homemail/main/scripts/install-updater.sh
chmod +x update.sh install-updater.sh
sudo ./install-updater.sh
docker compose up -d                  # HomeMail now shares update/
```

`./update.sh` also updates by hand, the same way. What an update did:
`journalctl -u homemail-update`. Your own changes to the Compose file
belong in `docker-compose.override.yml`, which the new
`docker-compose.yml` does not overwrite.

**Backing up** the database and the [secret key](#the-secret-key), which
belong together:

```
docker compose exec postgres sh -c 'pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Fc' > homemail-$(date +%F).dump
docker compose cp homemail:/data/secret.key ./secret.key.backup
```

Keep both somewhere other than this machine. To restore, or to move from
another machine, start the database alone, load the dump into it, and put
the content of the key file into `SECRET_KEY` in `.env` (or that machine's
`SECRET_KEY`, if it had one):

```
docker compose up -d postgres
docker compose exec -T postgres sh -c 'pg_restore -U "$POSTGRES_USER" -d "$POSTGRES_DB" --clean --if-exists --no-owner' < homemail-2026-12-12.dump
docker compose up -d
```

## Without Docker, for development

Postgres still runs in Docker; the program runs with Go.

```
cp .env.example .env     # then fill in the database passwords
chmod 600 .env           # .env holds secrets and is never committed
docker compose up -d     # starts only Postgres, on 127.0.0.1:5432
go run ./cmd/homemail serve
```

The setup code for the first user is in the server's output.

Use the same password for `POSTGRES_PASSWORD` and inside `DATABASE_URL`.
Database migrations run automatically; `migrate` runs them by hand. To get a
binary instead of using `go run`:

```
go build -o bin/homemail ./cmd/homemail
bin/homemail list
```

## The secret key

The passwords of the mail accounts added in the web interface are kept in
the database encrypted, with a key that is not in the database: a copy of
the database, from a backup for example, does not give them away.

Nobody has to make the key. The first time the server needs one, it makes
32 random bytes and keeps them in a file readable only by itself,
`~/.config/homemail/secret.key`, or `/data/secret.key` in Docker, a volume
of its own (`keys`). The log says so once:

```
level=WARN msg="made a new secret key for the passwords of mail accounts; back it up with the database" file=/data/secret.key
```

**Back up the key with the database.** Without it the accounts added here
cannot log in; they have to be removed and added again (their mail stays).
With Docker, the key is in the volume:

```
docker compose --profile app cp homemail:/data/secret.key ./secret.key.backup
```

To keep the key yourself instead, in a password manager say, set
`SECRET_KEY` in `.env` (make one with `openssl rand -base64 32`); it wins
over the file. Moving to it later means adding the accounts again, since
their passwords were encrypted with the old key.

## The first user

While the database has no user, the server makes a one-time setup code each
time it starts and writes it to its log, as the last line of the start:

```
level=WARN msg="no user yet: open the web interface and create the first one with this setup code (or use: homemail passwd <username>)" setup_code=7KQ2-M9XA-4TRD
```

The web interface then shows a form for it: enter the code with the
username and password you want to log in with (at least 10 characters).
This first user is the admin, and the account in `.env`, if there is one,
is theirs.
Case, spaces and dashes in the code do not matter. You are logged in at
once, and the code no longer works; a restart makes no new one, as there is
a user now. The code lives only in the server's memory, so a restart before
the first user is created replaces it. Wrong codes are counted like failed
logins.

Reading the log needs the same access as running the server, so whoever has
the code may create the first user. Still, create it before you open the
server to other devices.

Instead of the browser, `homemail passwd <username>` makes the user in the
terminal. It is also how a forgotten password is set anew:

```
docker compose exec homemail /homemail passwd john
```

## More users

Each user has mail of their own: an account belongs to the user who added
it, and nobody else sees it, its mail, its search results or its
notifications. The admin adds users under Users in the user menu. Each new
user gets a temporary password, shown once, to pass on; at the first login
with it they choose their own, and then add their accounts in the wizard.
New password on the same page makes another temporary one for a user who
forgot theirs, and ends their logins. Remove deletes a user with their
accounts and the mail stored of them; nothing changes on the mail servers.

Everyone changes their own password under Change password in the user
menu, which ends their logins on other devices. `homemail users` lists
the users, and `homemail accounts` whose each account is.

## Reaching it from your phone

The server speaks plain HTTP and listens on this machine only. To use it
from a phone or another computer, put something in front of it that speaks
HTTPS, and tell the server the address it is reached at with `PUBLIC_URL`:
requests to that name are let in, and the login cookie is then sent over
HTTPS only.

**Tailscale** puts your devices in a private network of their own, a
tailnet, so nothing is opened to the internet and no port is forwarded on
the router: only devices logged in to your Tailscale account reach
HomeMail. It is free for personal use. Once:

1. Make an account at [tailscale.com](https://tailscale.com) (a Google,
   Microsoft or GitHub login does).
2. In its admin console, under **DNS**, leave **MagicDNS** on and turn on
   **HTTPS Certificates**. That gives the machine a name such as
   `homeserver.tail1234.ts.net` with a real certificate.
3. On the machine that runs HomeMail, install Tailscale and log in; the
   second command prints a link to open in a browser:

   ```
   curl -fsSL https://tailscale.com/install.sh | sh
   sudo tailscale up
   ```

4. Let Tailscale serve HomeMail over HTTPS, to the address and port it is
   published on. With HomeMail on this machine only (the default):

   ```
   sudo tailscale serve --bg 8080
   ```

   On a home server with `HOMEMAIL_BIND=192.168.1.50`, the port is not on
   `localhost`, so name the address:

   ```
   sudo tailscale serve --bg http://192.168.1.50:8080
   ```

   `--bg` keeps it on, also after a restart. `tailscale serve status` shows
   the address it serves, such as `https://homeserver.tail1234.ts.net`, and
   `tailscale serve reset` stops it.

5. Put that address in `.env`, and start HomeMail again with
   `docker compose up -d`:

   ```
   PUBLIC_URL=https://homeserver.tail1234.ts.net
   TRUSTED_PROXIES=172.16.0.0/12,192.168.1.50
   ```

   `TRUSTED_PROXIES` is where Tailscale's requests come from, see below.
   For HomeMail in Docker that is Docker's network, and on a home server
   also the machine's own address; for HomeMail run without Docker it is
   `127.0.0.1`. To check it, log in from the phone: the `ip` of that login
   in `docker compose logs homemail` should be the phone's Tailscale
   address (`100.x.y.z`), not one of these.

6. On the phone (or any other computer), install the Tailscale app, log in
   with the same account, and open the address. Install HomeMail from there
   as an app, and turn notifications on.

To let someone else in, such as family, share the machine with them in the
admin console (**Share** next to it) or invite them to the tailnet, and add
them as a [user](#more-users) of HomeMail. Without Tailscale on a device,
the address does not open.

**A domain and Caddy**, which gets a certificate by itself. A Caddyfile:

```
mail.example.com {
	reverse_proxy 127.0.0.1:8080
}
```

with `PUBLIC_URL=https://mail.example.com` and `TRUSTED_PROXIES=127.0.0.1`.
Other proxies must pass the `Host` header on as it came (nginx:
`proxy_set_header Host $host;`) and the client's address in
`X-Forwarded-For`.

`TRUSTED_PROXIES` says whose `X-Forwarded-For` to believe, so that failed
logins are counted by the real client's address and not all by the proxy's.
Name only the proxy: anyone else's header is ignored, or a client could pick
its own address. With the server in Docker, the proxy's requests come from
the Docker network, such as `172.16.0.0/12`.

Then the interface can be [installed as an app](web-interface.md#installing-it-as-an-app),
and [notifications of new mail](web-interface.md#notifications-of-new-mail)
turned on: browsers allow them only over HTTPS or on `localhost`.

## Configuration

Settings come from environment variables; a `.env` file in the working
directory is read first, and real environment variables win over it.
Passwords are never printed: the configuration masks them when shown.

| Variable | Default | Meaning |
| --- | --- | --- |
| `DATABASE_URL` | | Postgres connection string (required) |
| `SECRET_KEY` | | Encrypts the passwords of added accounts: 32 random bytes in base64, from `openssl rand -base64 32`. Optional: without it the server makes a key and keeps it in `SECRET_KEY_FILE`, see [The secret key](#the-secret-key) |
| `SECRET_KEY_FILE` | `~/.config/homemail/secret.key`; `/data/secret.key` in Docker | Where the server keeps the key it makes when `SECRET_KEY` is not set |
| `POSTGRES_USER`, `POSTGRES_PASSWORD`, `POSTGRES_DB` | | Used by `docker-compose.yml` to create the database |
| `HTTP_ADDR` | `127.0.0.1:8080` | Address `serve` listens on |
| `PUBLIC_URL` | | Comma-separated addresses the interface is reached at through a reverse proxy or Tailscale, such as `https://mail.example.com`; their names are let in, and over https the login cookie is Secure. The first https one also goes to the push services with every notification, as the contact they ask for |
| `TRUSTED_PROXIES` | | Comma-separated IP addresses or networks of reverse proxies whose `X-Forwarded-For` is believed, such as `127.0.0.1` |
| `SYNC_INITIAL_LIMIT` | `50` | How many of the newest messages the first sync of a mailbox downloads; older ones come on demand |
| `SYNC_INTERVAL` | `5m` | How often `serve` syncs on its own, as a Go duration (`90s`, `5m`, `1h`); `0` turns it off; at least `30s` |
| `SYNC_MAILBOXES` | all | Comma-separated mailboxes to sync besides INBOX, as the server names them, e.g. `[Gmail]/Sent Mail, [Gmail]/Trash`; only for the `.env` account |
| `HOMEMAIL_VERSION`, `HOMEMAIL_IMAGE` | `latest`, `ghcr.io/vedranw/homemail` | Used by `docker-compose.yml`: which release runs (`0.5` takes only its fixes), and from which registry |
| `UPDATE_CHECK` | `true` | Let the server ask GitHub whether a newer release is out, for the admin's Updates dialog; `false` never asks |
| `UPDATE_DIR` | `/update` in Docker | The folder shared with the machine's updater, for the Update button (see [On a home server](#on-a-home-server)) |
| `UPDATE_BACKUP` | `false` | Used by `update.sh`: `true` runs `./backup.sh` before starting a new version |
| `WEB_DIR` | | Read the web interface from this folder instead of the built-in copy (development) |
| `TEST_DATABASE_URL` | | Database for the integration tests, see [Development](development.md) |

An account can also be set up in `.env` instead of the wizard; all three
`IMAP_` settings come together or not at all.

| Variable | Default | Meaning |
| --- | --- | --- |
| `IMAP_HOST` | | IMAP server, e.g. `imap.gmail.com` |
| `IMAP_PORT` | `993` | IMAP port |
| `IMAP_USERNAME` | | The login, usually the e-mail address |
| `IMAP_PASSWORD` | | Its password or app password |
| `IMAP_TLS` | `true` | Encrypt the connection; `false` is for local test servers only |
| `SMTP_HOST` | `smtp.gmail.com` | SMTP server |
| `SMTP_PORT` | `465` | SMTP port |
| `SMTP_USERNAME` | `IMAP_USERNAME` | SMTP login, also the sender address |
| `SMTP_PASSWORD` | `IMAP_PASSWORD` | SMTP password |
| `SMTP_TLS` | `true` | Encrypt the connection from the start (port 465) |
| `SMTP_STARTTLS` | `false` | With `SMTP_TLS=false`: start plain and switch to TLS before logging in (port 587). Without either the connection is plain text, for local test servers only |
