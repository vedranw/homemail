# How it works

## The local copy and sync

The mail server is the source of truth. The program keeps a copy of the mail
in Postgres, so listing, opening and searching never wait for the mail
server. Every change (read, star, move, delete, send) goes to the IMAP or
SMTP server first, and the local copy is then updated with what the server
reports. A failure in between leaves the copy stale, never wrong: the next
sync repairs it.

**What a sync does.** Every mailbox the server has is synced (Gmail: INBOX,
All Mail, Sent, Drafts, Spam, Trash, Starred, Important and your labels),
INBOX first and by itself, so new mail is there soonest, then by itself the
mailbox that holds all mail (Gmail's All Mail), then the others. When
several of them were never synced, as when an account was just added, they
go three at a time, each over a connection of its own: most of a first sync
is waiting for the server to send the mail, and it sends to three
connections about as fast as to one. Later syncs, which find a few new
messages at most, go over one connection, which the server keeps logged in
from one sync to the next: a login costs a second, and when Gmail is asked
for many, several. Before syncing, it asks the server about every mailbox at
once (STATUS: the next UID, the number of messages, and HIGHESTMODSEQ, which
grows with every change, a flag included). A mailbox the server describes as
it did when its last complete sync began has not changed, and is skipped:
so a sync that finds nothing new takes one round trip instead of three per
mailbox, half a second instead of several seconds on Gmail. Gmail keeps one
HIGHESTMODSEQ for the whole account, so any change, new mail or a message
read, has every mailbox synced again. A server without HIGHESTMODSEQ
(CONDSTORE) always gets the whole sync. `SYNC_MAILBOXES` limits it to some. The first sync of a mailbox takes
only the newest `SYNC_INITIAL_LIMIT` messages; older ones are fetched 50 at a
time when the list in the web interface is scrolled to the end of what is
stored. Progress is saved after every batch of 50 messages, so an interrupted
sync continues where it stopped. A mailbox that fails is reported and the
others are still synced. Each mailbox remembers its role (inbox, sent, trash,
junk, ...) from the server's special-use attribute. Gmail keeps one message
in several mailboxes (INBOX, All Mail, Important), so it is stored once per
mailbox, but downloaded only once: before downloading, a sync asks for each
message's Message-ID, size and arrival date on the server, and copies a
message stored already with the same three. The size and the date are set by
the server, so a stranger's mail with a borrowed Message-ID cannot pass for
another. That is why All Mail comes right after INBOX: the mailboxes after it
find most of their messages stored already.

**Large attachments stay on the mail server.** A message up to 512 KB is
downloaded whole; a larger one comes without its parts over 128 KB other than
its text, so a mail with a 17 MB video arrives in a second instead of half a
minute. To know which is which, a sync first asks for the size and the
structure (the parts, with their types and sizes) of a batch of messages in
one command, then sends every download at once: the small messages in one
command, the wanted parts of each large one in its own, without waiting for
one answer before sending the next command. Such an attachment is fetched
when it is opened, passed on to the browser as it arrives, and then kept in
the database, so the next time is instant. The server keeps a second IMAP
connection for this, so marking mail as read never waits for a download.

**New mail within seconds.** `serve` syncs every account when it starts and
then every `SYNC_INTERVAL`. Besides, it keeps an IMAP connection waiting with
IDLE: the mail server reports new and removed mail as it happens, and a sync
fetches it within seconds. A lost connection is replaced, with pauses that
grow while the server stays unreachable. Gmail does not report flags changed
in another client this way; those come with the next timed sync. If a sync is
asked for while one runs, one more runs right after it, so nothing that
arrived meanwhile waits for the timer. After every sync an event goes out on
`/api/events`, and the web interface reloads what changed.

**One sync at a time.** Only one sync of an account runs at a time, also
across processes: a Postgres advisory lock keeps the `sync` command and the
server from syncing at the same moment, and the `sync` command then says that
another sync is running. Such a lock belongs to a database connection and
goes with it, so a crash never leaves an account locked. All locks of a
process share one connection, apart from those the queries use, so any number
of accounts can sync at once without the web interface waiting for a
connection. On Ctrl+C a running sync stops after the batch it is on, and the
server waits for it before it exits.

**Several accounts.** Each account gets its own sync on the timer, its own
watch for new mail and its own connections, so a slow server or a long sync
of one never holds up another.

**Changes.** Changes to mail share one IMAP connection per account, kept open
between requests and used by one request at a time, so a change takes a few
hundred milliseconds. Before any change the program checks that the mailbox was
not renumbered on the server since the last sync (`UIDVALIDITY`); if it was,
nothing is changed and you are asked to sync first. A connection kept open may
not have heard of mail that just arrived, and the server ignores a change to it
without an error; so a message it does not find is looked for again after the
mailbox is selected anew, before it counts as gone. `delete` moves to Trash:
with Gmail, IMAP's usual "mark deleted and expunge" would only remove a label
and keep the message in All Mail. Deleting for good is allowed only in Trash
and Spam, as `\Deleted` and `UID EXPUNGE` of that one message.

## Calendars

An account's calendars are copied into Postgres like its mail. They come over
CalDAV, the protocol Google, iCloud, Fastmail and
Nextcloud share; for now with Gmail accounts, where the server is known
(`CalendarServer` in `internal/accounts`).

**The login is the mail's app password.** Google wants OAuth at its present
CalDAV address, for which everyone who runs HomeMail would have to register a
project at Google. Its older address, `www.google.com/calendar/dav`, takes
the app password. Google no longer supports it, so it may stop one day; the
mail would not notice.

**What a sync does.** After every sync of the mail the account's calendars
follow, on their own, so the mail does not wait for them, and their failing
does not count as a failure of the mail. The server gives each calendar a
tag that changes with every change in it (CTag): the same one as last time
means there is nothing to do. Otherwise the server is asked what changed
since the last sync (`sync-collection`, RFC 6578), and the new and changed
events are downloaded 50 at a time. If it has forgotten when that was, or
cannot tell, every event's version (ETag) is compared instead. How far a
sync got is kept only when it is complete, so one that was interrupted is
repeated, without downloading again what is stored.

**A change goes to the server first**, like one of the mail, and only then
into the copy. It names the version it was made from (`If-Match` with the
ETag), so if the event was changed on a phone a moment ago, the server refuses
and nothing is lost: the copy gets the newer version, and the user is told.
A new event is only put where there is none yet (`If-None-Match`). After each
change a sync looks for others.

In the event itself only the lines that change are rewritten. Its reminders,
the link of a video call and whatever else HomeMail does not know stay as they
were, and a changed time stays in the time zone the event was made in.

**Guests.** An event with guests names who organizes it (`ORGANIZER`) and who
is asked (`ATTENDEE`), each with an answer (`PARTSTAT`). Only the organizer
may change or delete it; HomeMail knows the user by the account's address,
with Gmail's dots and `+` left out. Adding or taking away guests rewrites only
their lines; the others keep their answers, and a room or the organizer's own
line stays. The calendar server then writes to each guest, Google does: it
sends the invitation, every change and the cancellation itself, and cannot
be told not to over CalDAV.

**Invitations in mail** (iTIP, RFC 5546) carry the event as a part of type
`text/calendar`, with a method: `REQUEST` invites or changes, `CANCEL` calls
off, `REPLY` is a guest's answer. The message view shows what it says and, if
the event is already in one of the account's calendars (by its `UID`; Google
puts it there), the answer given there. An answer is only sent when asked
for, and only to the organizer:

1. If the event is in a calendar of the account, the user's `PARTSTAT` is
   changed there, in every occurrence, and the calendar server tells the
   organizer (RFC 6638). The event's version (`SEQUENCE`) stays: an answer
   is not a change.
2. If it is not, or the server refuses (it may let only the organizer
   change it), the answer goes by mail (iMIP, RFC 6047): a `METHOD:REPLY`
   with the event's `UID` and version and the user alone as a guest, which
   the organizer's calendar takes in. If the server does not answer at all,
   nothing goes by mail: the answer may be in the calendar.

HomeMail never puts an event into the calendar by itself, nor answers one.

**A change to an event that repeats** says how much of it is meant. The event
is one object on the server, a rule (`RRULE`) with its exceptions:

- *Only this one* adds an exception: the day with its changes
  (`RECURRENCE-ID`), or, when deleted, a day left out (`EXDATE`).
- *This and all that follow* makes two events of it. A new one with an
  identifier of its own takes the rest, and the rule of the old one ends
  before it. The new one is made first: if the server then refuses the change
  of the old one, the new one is deleted again; if it does not answer, both
  stay, so at worst there is something twice, never nothing.
- *All* moves the rule and its exceptions by the same number of days and
  hours. A rule such as "the last Friday" cannot be moved to another day, and
  is refused rather than guessed.

**Repeats are counted when asked for.** An event is stored as the server sent
it (iCalendar), with the first and the last moment it takes; a birthday that
repeats forever is one row. Which of its days fall into a month is worked out
for each request, in the reader's time zone: a meeting every Monday at 9:00
stays at 9:00 when summer time begins, and what was moved, cancelled or left
out is taken into account. Time zones with names of their own, as Outlook
writes them, are read from the event itself.

**Events are not trusted.** An invitation puts a stranger's event into your
calendar. One that cannot be read is skipped and the rest still shown, and the
work for a repeat rule is bounded, however absurd it is. The web interface
shows a description as text, also one written in HTML, and each link by the
address it leads to. The login goes to the one server only, also when its
answers name another.

## Blocked senders

Each user has a list of senders they blocked (migration 0020): addresses, or
domains, which stand for every address there and at the domains below. It
holds for all of their accounts.

After every sync of INBOX, and before anyone is notified of new mail, the
server looks there for mail from them and moves it to the mailbox the mail
server marks `\Junk`. Nothing is deleted. What cannot be moved, say because
the connection broke, stays in INBOX and is tried again after the next sync;
so it does on a mail server that marks no such mailbox.

A block is about what comes after it. The mail that is there already stays,
unless you ask for it to be moved as well, and so does old mail that is only
stored later, with a new account for example. Moving a message of a blocked
sender back to INBOX does not last: to get their mail again, unblock them.
The web interface offers that when you move one there.

Domains where anyone can have an address, such as `gmail.com`, cannot be
blocked whole, and neither can your own addresses. Nor can relays that hide
an address behind one of their own, such as Sign in with Apple
(`privaterelay.appleid.com`) or Firefox Relay (`mozmail.com`): the mail of
every shop someone gave such an address comes from there. Since the server does the
moving, another mail program may show the message, and notify you of it, in
the seconds before. The `sync` command moves nothing; the server does, after
its next sync.

## Search

The index is Postgres full-text search (migration 0010): a list of the words
of each message, kept by Postgres itself as messages are stored, with a GIN
index over it, and the `unaccent` extension for the accents. The subject
weighs most, then the sender, then the recipients, then the text. The
operators of the search box are read by `internal/search` and become SQL
conditions.

Mail that is only on the mail server, older than what the sync stored, is
searched there with IMAP SEARCH (on Gmail in All Mail, which holds the rest;
elsewhere in every mailbox but Trash, Spam and Drafts). Up to 50 matches,
newest first, are downloaded without their large attachments, and the search
runs again. IMAP matches parts of words but does not ignore accents, so type
them there. Such a message is stored apart from the run of newest messages
the sync keeps (migration 0011): it shows in searches and opens like any
other, but not yet in its mailbox's list; the sync checks its flags and
whether it is still there, and it joins the list when loading older mail
reaches it, without being downloaded again.

## Sending

Messages are plain text (UTF-8). With files the message is
`multipart/mixed`, the text first and each file after it in base64, under
its own name. Bcc recipients get the message, but no header names them. A
server that says how large a message it takes (`SIZE` in its greeting) is
checked before the upload starts, so a message that is too large fails at
once.

**The copy in Sent.** SMTP only delivers a message; keeping a copy is up to
the mail program, which puts it in the Sent mailbox over IMAP (APPEND).
Gmail is the exception: it puts what goes through its SMTP server in Sent
Mail by itself, so a second copy from HomeMail would show every message
twice. So after a message is out, HomeMail appends it, marked as read, to
the mailbox the server marks `\Sent` (SPECIAL-USE, RFC 6154). A server that
marks none (some Dovecot setups, Courier) gets the first of `Sent`,
`Sent Items`, `Sent Messages` and `Sent Mail` it has, at the top or under
`INBOX.`, and that one is treated as Sent from then on; with none of them a
`Sent` mailbox is made, as Thunderbird would. The copy names the Bcc
recipients in a `Bcc:` header, so you can see whom it also went to; the
recipients' copy never does. A sync starts right after, so it shows in
Outgoing mail.

Each account has the setting on its card on the Accounts page (`save_sent`
in the database, migration 0022). Until it is changed it is off for Gmail
(`imap.gmail.com`) and on for every other server. Turn it off if sent mail
shows up twice: some other providers keep a copy too. If the copy cannot be
made (the server is down, the mailbox is over its quota), the message is
still sent and is not sent again; the answer says so and the web interface
shows a warning. Read receipts sent and one-click unsubscribe mail are
messages of the program, not yours: they are not kept.

## Notifications of new mail

They use Web Push, which every current browser has. The server never talks
to the browser itself: each browser has a push service (Google's for Chrome
and Android, Mozilla's for Firefox, Apple's for Safari) that keeps a
connection to it anyway. When notifications are turned on, the browser
subscribes there and gives the server the address it got (the endpoint),
its public key and a shared secret. They are kept with the login, so
logging out, out on every device, or a login running out ends them too.

**What is announced.** After every sync of INBOX, the server looks for what
came since the last look: each mailbox remembers the highest UID it
announced (migration 0012). Mail that is already read, mail sent more than
a day ago (moved back from the archive, say) and messages found by a search
on the mail server are left out. The very first look only sets the mark,
so the mail already there is never announced, and a new `UIDVALIDITY`
starts over the same way. Mail that the `sync` command brought in is
announced after the server's next sync of INBOX.

**One push per sync and account**, to every browser at once: how many
messages, and the sender and subject of the newest five. It is
encrypted for that browser alone (RFC 8291: ECDH on P-256, HKDF, AES-128-GCM),
so the push service passes it on without being able to read it, and signed
with the server's own key (VAPID, RFC 8292), which is made on the first
start and kept in the database. The push service keeps it for a day for a
phone that is off, and replaces it with a newer one for the same account
(`Topic`). A browser that is gone (404 or 410 from its push service) is
forgotten. The service worker shows it, and joins it with the account's
notification that is still there. Everything is the Go standard library:
`internal/push`.

**What the push services see**: the server's address and public key, the
time and size of each push, and with VAPID a contact address: the first
https `PUBLIC_URL`. Apple's service refuses pushes without one. Never
the mail.

**The endpoint comes from the browser**, so in effect from whoever is
logged in, and the server must not be made to send requests anywhere it
is told. It has to be `https`, and the server connects only to public
internet addresses: not to this machine, the home network, Docker's or
Tailscale's addresses. That is checked on the address actually dialled,
after the name was looked up, so a name that points to `127.0.0.1` does not
get through either.

## HTML from a mail

HTML from a mail is written by a stranger, so it is defended in layers. The
HTML is sanitized with an allowlist
([bluemonday](https://github.com/microcosm-cc/bluemonday)): no scripts,
forms, frames, event handlers or CSS that loads URLs. External images are
blocked unless asked for, because a tracking pixel tells the sender when and
where the mail was read; inline images (`cid:`) point to the attachment
route. A `Content-Security-Policy` header then forbids scripts and outside
content in the browser, even if something got past the sanitizer, and
sandboxes the page even when it is opened directly. The web interface shows
it in a sandboxed iframe, and everything else from a mail is inserted as
text, never as HTML.

**The old message under a reply folds away** behind a "•••" button, as in
other mail programs, so that the new text stands out (`internal/quote`).
Every mail program marks it differently: Gmail, Yahoo, Thunderbird and
Proton Mail with a class, Outlook with an id or only with its
From/Sent/To/Subject block, Apple Mail with `<blockquote type="cite">`, and
plain text with "-----Original Message-----" or lines starting with `>`.
In HTML the fold is a `<details>` element, put in before the sanitizer runs,
so it opens without a script; in plain text the server tells the interface
on which line the old message begins. Quotes followed by new text are
answers between the old lines and stay as they are. A forward, and a reply
with nothing above the old message, show it open.

**Tracking pixels stay out**, also when the user shows a mail's images
(`internal/tracking`). A pixel is an image that is there only to be loaded:
its server learns that, when and from which address the mail was opened.
Images that are tiny (2×2 pixels or less) or hidden by their style, and
images from known tracking services (SendGrid, Mailchimp, HubSpot,
Mailtrack, Amazon SES and more), are taken out of the HTML before it is
sanitized; the message says how many there were.

## Read receipts

A read receipt (RFC 8098) is the opposite of a pixel: the recipient's mail
program asks its user, or does as set up, and only then sends a short
report back. Gmail and Apple Mail never send one, so a missing receipt
means nothing; one that comes back means the message was opened.

- **Asking for one**: "Ask for a read receipt" when writing adds a
  `Disposition-Notification-To` header with the sender's address.
- **Receiving one**: the report is a `multipart/report` with a
  `message/disposition-notification` part naming the original by its
  Message-ID. The sync stores it like any mail and notes in
  `read_receipts` that the original was displayed, by whom and when. Mail
  you sent then shows ✓✓ in the list and "Read" in its headers.
- **Being asked**: a message with the header shows a bar with "Send read
  receipt" and "Don't send". Either answer is kept in `receipt_answers`, by
  Message-ID, so the copy in another mailbox does not ask again and at most
  one receipt goes out. Nothing is sent without the user's click, and
  messages in Spam and Trash do not ask: spam uses receipts to learn that an
  address is read.

Attachments are cut out of the original message when asked for. PNG, JPEG,
GIF and WebP pictures are shown by the browser, so inline images work; every
other type, HTML and SVG included, is always downloaded and never opened in
the browser, where it could run scripts. Inline images are loaded by the
sandboxed frame, which sends no cookie, so their addresses carry a signature
instead: an HMAC with a key that lives only in the server's memory, valid for
that one attachment for 12 hours.

## Login and sessions

A login lasts 30 days and is extended while it is used. The cookie holds a
random token and is `HttpOnly` (scripts cannot read it) and `SameSite=Lax`,
and `Secure` when `PUBLIC_URL` is https; the database keeps only the token's
SHA-256, so its contents alone do not let anyone in. Passwords are stored as
argon2id hashes.

A wrong name and a wrong password get the same answer, and failed logins are
logged and counted: after 5 from one address, or 20 for one username from
anywhere, within 15 minutes, logins from there or for that name wait until
the 15 minutes are over (429, also with the right password). At most 4
passwords are checked at once, since each check costs much CPU and memory on
purpose. Log out on every device ends every session of the user.

A server that starts without a user makes a setup code: 12 random
characters of Crockford's base32 (60 bits), kept only in memory and written
to the log. `POST /api/setup` checks it in constant time and creates the
first user in one transaction that locks the `users` table, so two setups at
the same moment cannot both succeed; after that the code is cleared. Wrong
codes count against the address like failed logins, and all of them together
against one shared counter, so the limit of 20 per 15 minutes holds however
many addresses try. Two more
checks keep other web pages away from the API; see
[Requests from browsers](api.md#requests-from-browsers).

## Users and whose mail is whose

Each account row has a `user_id`: the user who added it. The server runs
every account, but each request sees only the logged-in user's: the lookups
of an account, a mailbox or a message all go through one check, and what
is not theirs answers 404, as if it did not exist. Search looks in their
accounts only, the live events of a sync reach only the owner's browsers,
and so do the push notifications of new mail. The account in `.env` syncs
before anyone has logged in; until the first user exists it belongs to
nobody, the admins see it, and the first user takes it.

A temporary password, which an admin makes for a new user or one who
forgot theirs, is 16 random characters of lower case letters and digits
without the ones that look alike (80 bits). Only its hash is stored, with
`must_change_password` set: such a login may ask who it is and set a new
password, and gets 403 for anything else. Changing one's own password asks
for the current one, counted like a failed login when wrong, and ends the
user's other logins.

The passwords of mail accounts are kept in the database encrypted with
AES-256-GCM, with the key in `SECRET_KEY` or in the key file the server makes
(see [The secret key](setup.md#the-secret-key)) and the account's address
bound to each one, never as typed.

## The dashboard

Counting needs only a few header fields of each message (From, Message-ID,
List-Id, List-Unsubscribe, List-Unsubscribe-Post, Auto-Submitted,
Precedence), a few hundred bytes,
which come straight from the mail server. So it covers every message of the
period, also those the sync has not downloaded, and a month takes seconds.
On Gmail it counts All Mail and Spam; elsewhere INBOX, Sent, Archive and
Junk. A message in two of them counts once. What is counted stays in the
database, so the page shows it at once and then asks the server only for
what is new. It counts what arrived: moving or deleting a message later
does not take it off the count.

- **Newsletter:** has `List-Id` or `List-Unsubscribe`.
- **Notification:** says it was sent automatically (`Auto-Submitted`,
  `Precedence: bulk`), or comes from an address such as `no-reply@`.
- **Spam:** is in the junk mailbox. **Sent:** is in Sent, or from your own
  address.
- **Domains** are counted by the part a company registers: `news.shop.com`
  counts as `shop.com`.
- **Unsubscribing** takes the link of the newest issue. With
  `List-Unsubscribe-Post: List-Unsubscribe=One-Click` and an https link
  (RFC 8058) the server POSTs `List-Unsubscribe=One-Click` to it, without
  cookies; opening such a link in a browser usually does nothing. The link
  comes from a stranger, so the server connects only to public addresses
  (not to the local network, Tailscale or itself), follows no redirects and
  gives up after 20 seconds. A `mailto:` link gets a mail with its subject,
  or "unsubscribe".
