# The web interface

Start the server with `homemail serve` (or Docker), open
`http://localhost:8080` and log in. On the first start there is no user yet:
the page asks for the setup code from the server's log and makes your login
with it (see [The first user](setup.md#the-first-user)). That first user is
the admin. The browser's password manager can fill the form in. Each user
sees only their own mail. To use it from a phone,
see [Reaching it from your phone](setup.md#reaching-it-from-your-phone).

## Reading mail

- **Mailboxes** are on the left, named and ordered by their role as in Gmail,
  whatever the server calls them, with unread counts. Starred and Important
  hang under Inbox, joined to it by a line; Sent and Drafts under Outgoing
  mail, which lists both in one, newest first. Archive, All Mail, Spam, Trash
  and then your labels follow. Gmail has no mailbox for archived mail; its
  Archive here is All Mail without what is also in the inbox, Sent, Drafts,
  Spam or Trash. On a server that marks no mailbox for archiving, the one
  named Archive is taken for it. With more than one account, each account's
  mailboxes come under its name; a click on the name folds them away, and then
  the name shows the new mail in its inbox. This browser remembers which
  accounts are folded. On a phone the mailboxes are a row to swipe, without
  the tree.
- **The list** is in the middle. An arrow tells mail received (↙) from mail
  you sent (↗), which shows whom it went to; All Mail holds both. It loads
  the next 50 messages by itself as you scroll near its end, and at the end
  of what is stored it fetches older mail from the mail server.
- **The open message** is on the right. A mail's HTML is shown in a
  sandboxed frame with external images blocked, so the sender cannot see
  that you read it; Show images loads them. Tracking pixels, the invisible
  images that tell a sender when a mail was opened, stay out even then, and
  the bar says how many were blocked. Attachments open or download from the
  list under the headers.
- **Replies and forwards**: the older conversation quoted under a reply
  folds away behind •••, which shows it again. A forward, or a reply with
  nothing above the quote, shows it open.
- **Read receipts**: when a sender asks to be told that you opened their
  mail, a bar above it asks you: Send read receipt, or Don't send. Nothing
  goes out without your click, and you are asked once per message; never in
  Spam, Trash, Sent or Drafts.
- **Invitations**: a mail that brings an event, as Google Calendar sends
  them, gets a card above the text: the title, when and where, who organizes
  it, and the guests with their answers (a click opens the list). Yes, Maybe
  and No answer it, the answer you gave pressed; Show in calendar opens the
  panel at that day, with the event open. The answer goes into your calendar
  if the event is there, which tells the organizer; otherwise, or if the
  calendar server will not take it, it goes to the organizer by mail. A
  short message says which. A cancelled event says so and is crossed out,
  and a guest's answer to your invitation says, for example, "Ana accepted".
  Nothing is answered, and nothing put into the calendar, without your click.
- **On a phone** the mailboxes are a row to swipe, and the list and the
  message take turns.
- **The address** says what is shown (`#/mailbox/3/message/42`), so the back
  button works.
- **New mail** shows up by itself, without a click; the header says how much
  new mail the inboxes hold, and the tab title shows the unread count.
- **Short messages**, such as "Moved to Trash." or what went wrong, come at
  the bottom right and close by themselves, after 5 seconds or 10 for an
  error (the bar under one counts down, and waits while the pointer is on
  it); × closes one at once.

## Searching

The search box in the header (or `/` anywhere) searches the mail of all your
accounts as you type, with the operators of the
[`search` command](commands.md#search). The results come in the list, each
with its mailbox and a piece of its text, the words found marked; Escape goes
back. A button under the results also searches the mail servers, for older
mail that was never downloaded.

Above the results, **Everywhere** looks for the words in the whole message
(subject, sender, recipients and text), and **Sender** only in who sent it,
its name and address, for when you know who wrote but not what about: each
word becomes `from:word`, without typing the operator. The address shows
which: `#/search/<words>` or `#/from/<words>`. In an open message, **All
mail from this sender** next to the sender lists everything from that
address.

## Changing mail

Opening a message marks it as read. Its toolbar marks it unread again, stars
it, moves it to another mailbox or deletes it (to Trash), and Spam moves it
to the spam mailbox.

- In the **Inbox**, Archive takes it out of the inbox without deleting it:
  to the server's Archive mailbox, or with Gmail to All Mail, which only
  takes its Inbox label away (it keeps its star and other labels), so it
  shows in Archive. A server with neither gets a mailbox named Archive the
  first time.

- In **Trash and Spam**, Delete forever deletes it on the mail server for
  good, after asking. The list's head there has Empty Trash or Empty Spam,
  which deletes every message there for good, also older ones not stored here.
- In **Spam**, Not spam moves it back to the inbox, which also teaches the
  server's spam filter.

**Block sender**, next to the sender's address, sends their mail to Spam from
now on: of that one address, or of everyone at its domain (not offered where
anyone can have an address, such as gmail.com, nor for relays such as Sign in
with Apple, which pass on the mail of many senders). Unless you untick it, what the
inbox holds of them goes there too. Nothing is deleted, and it counts for all
your accounts. For a blocked sender the button is Unblock sender. **Blocked
senders** in the menu under your name lists them, unblocks them, and takes an
address or a domain typed by hand. Moving a blocked sender's message back to the
inbox asks to unblock them first, since it would not stay there. The button is
missing where the mail server has no spam mailbox; see
[How it works](how-it-works.md#blocked-senders).

Read and starred show at once and are undone if the mail server refuses.

### Several at once

Each line of the list has a tick box. Shift+click ticks every line between
it and the one ticked before, and the box at the top ticks every line
loaded so far. While anything is ticked, a bar takes the place of the
list's head: mark read or unread, star or unstar, labels, Move to, Archive
(for those in the inbox), Delete and Spam, for all of them in one go, and × or Escape unticks them. In the
labels, a label only some of them have shows a dash; left so, it stays as
it is on each. Move to and labels are there while the ticked messages are
of one account. In Trash and Spam Delete deletes for good, after asking,
and in Spam, Not spam takes them back to the inbox.

A message that cannot be changed does not stop the others; it stays
ticked, and a message at the bottom says why.

## Labels

Under the server's own mailboxes come **Labels**: with Gmail its labels,
with other servers your folders. The + next to the heading makes a new one,
with a name and a colour; a / in the name puts it below another, such as
Work/Projects. In a label, Edit label at the head of its list renames it,
changes its colour or deletes it, after asking.

The label is made, renamed and deleted on the mail server, so Gmail on the
web and on the phone shows the same. Deleting a Gmail label keeps its
messages in All Mail and their other labels; on other servers the messages
in the folder go with it. A label with labels below it is deleted only once
those are. The colours are kept by HomeMail alone. A label deleted or renamed
in another program is gone from here with the next sync, and a renamed one
comes back under its new name.

In the list, a message's labels stand before its subject, all but the
label shown; a click on one opens it. The labels of the open message are
under its subject, each in its colour: a click opens the label, the × takes
it away. Labels in the toolbar lists all
of the account's labels to tick and untick, and New label… makes one and
gives it to the message at once. With Gmail the message stays one message
with several labels. Other servers keep a copy in each folder, which is
read, starred and deleted on its own; taking away the folder that holds
the last copy is refused, as it would delete the message, so move it
instead. A copy in Trash or Spam does not count, since it goes when they
are emptied.

## Writing

New message writes a mail, and Reply or Reply all answers the open one.
Ctrl+Enter sends, and a message at the bottom right says whom it went to.

- **Files:** Attach files adds files to either, as does dropping them on the
  form, up to 25 MB together; × takes one away again. An answer can be a
  file alone.
- **Bcc** recipients of a new message get it without anyone else seeing
  that they did.
- **From:** a new message goes out from the account whose mail is shown, or
  the one picked under From; a reply from the account the message came to.
- **Ask for a read receipt** asks the recipient's mail program to say when
  it is opened. Many never do (Gmail, Apple Mail), and others ask their user
  first. When one comes back, the message shows ✓✓ in the list and who read
  it when under Read in its headers.
- **Sent:** a copy of what you send goes into the account's Sent mailbox and
  shows in Outgoing mail after the next sync, which starts at once. Gmail
  keeps the copy itself; for other servers HomeMail puts it there (see
  [Accounts](#accounts)). If that fails, the message is still sent, and a
  warning says that no copy is in Sent.

## The calendar

Calendar, next to New message, opens a panel that slides in from the right.
The mail moves over for it, so you can read a message with the calendar
beside it; in a narrow window the panel lies over the mail, and on a phone it
covers it, where Back closes it. A click on the clock at the bottom right
opens it too, and ×, Escape or the same button closes it.

It shows the calendars of your Gmail accounts; other providers' do not come
yet. At the top are the days of a month, with a dot in the calendar's colour
for each one that has something on that day. Choose a day there with a click
or the arrow keys, and how much the list below shows:

- **Day**: that day;
- **7 days**: that day and the 6 after it; the calendar always opens with
  this, from today on;
- **30 days**: that day and the 29 after it;
- **Year**: the twelve months at once, the days with events shaded, and how
  many each month has. Choose a month, and then a day of it, to see only
  their events; Whole month and Whole year lead back.

A click on an event shows the rest: the place, the description with its links,
who organizes it and the guests with their answers, and which calendar it is
in. ↻ marks one that repeats; Not answered or Not going, one you are invited
to. With more than one
calendar, their names are under the days, and a click hides or shows one;
this browser remembers which are hidden.

**New event** at the top opens a form: the title, whether it takes whole days,
when it begins and ends, the calendar (the last one you used, if you have
more than one), the place, a description and the guests: their addresses,
separated by commas. It begins with the day chosen above. When you move the beginning, the end moves along. How the dates and
hours are written there is up to the browser and its language.

**Repeat** makes it take place again every day, week, month or year, or every
2, 3 or more of them; a weekly one on as many days of the week as you tick.
It goes on without an end, until a day, or so many times. In a month without
the day, such as the 31st, there is none.

An opened event has **Edit** and **Delete**. Both change the account's own
calendar, so your phone and Google Calendar show it too. If the event was
changed elsewhere in the meantime, nothing is overwritten: the panel shows it
as it is now, and you can open it again. One in a calendar you can only read,
such as holidays, has no buttons. An event cannot be moved to another calendar
here.

**Guests.** Only the organizer can change an event with guests. The calendar
server writes to each guest about it: Google sends the invitation, every
change and the cancellation by mail, and this cannot be turned off. An event
you are invited to has Yes, Maybe and No instead of Edit and Delete, as on an
invitation in mail.

For an event that repeats, both ask how much of it you mean:

- **Only this event**: the others stay as they are.
- **This event and all that follow**: what was before stays.
- **All of them, also those in the past**: with a new day or hour, all move
  by as much. What you once changed in a single one stays, except in the one
  you opened.

How it repeats can only be changed for the last two. An event made elsewhere
may repeat by a rule the form does not know, such as "the last Friday of the
month": it stays as it is, unless you choose another. Such an event can be
moved to another hour, but to another day only one at a time.

The calendar is copied after every sync of the mail, so what you change in
Google Calendar shows here within minutes, also while the panel is open. How
it works is in [How it works](how-it-works.md#calendars).

## The start page

Mail, top left, leads to a start page (`#/home`). At its top, Open inbox
opens the first account's inbox, and Sync mail syncs all your accounts now,
without waiting for the next round, and says what it brought ("3 new").
The round button with the same arrows beside the search box does the
same from every page.
Below come a card for each mailbox and a dashboard of the last 7 days, or
30 when you pick that, for the account picked there:

- how many messages came from people, from newsletters, from machines
  (notifications such as no-reply addresses) and as spam, plus what you sent;
- a column per day;
- the domains that sent the most and those that sent spam;
- the newsletters, with how many issues you read, and Unsubscribe.

Unsubscribe asks first, then does what the newsletter offers. Most offer a
one-click unsubscribe: HomeMail tells the sender itself, and no page opens.
Some give an address instead: HomeMail sends it a short mail from your
address. Either way the newsletter then says Unsubscribed. The rest have a
page, which opens in a new tab; what you do there HomeMail does not know.
If a sender does not take the one-click unsubscribe, the button becomes a
link to its page.

It covers every message of the period, also those the sync has not
downloaded; how it is counted is in
[How it works](how-it-works.md#the-dashboard).

## Accounts

The menu under your name picks light or dark colours, or follows the system
setting (the choice is remembered in the browser), and the language:
English, German, French, Spanish or Croatian, each with its flag. Until one
is chosen the interface speaks the browser's language, if it is one of those,
and English otherwise; dates, messages from the server and the notifications of
new mail follow the language too. The menu also leads to Accounts
(`#/accounts`), to Users (`#/users`) for the admin, and to Change password,
which asks for the current one and logs you out on your other devices. It
logs out, here or on every device (for a lost phone), and at its bottom
says which version of the program runs.

A thin line at the bottom says when the mail was last synced ("Synced 3 min
ago", the exact time on hover), with a tick; a spinning arrow while a sync
runs, and a warning when the last one failed. With several accounts it shows
the oldest of their last syncs. At its right are the date and time, day first
and in 24 hours in every language (`20.12.2026 15:41`).

Accounts lists the accounts; Remove deletes an added account's mail stored
here, never anything on the mail server. With more than one account, the
arrows beside each move it up or down; on a computer an account's name in
the list of mailboxes can also be dragged onto another's, and takes its
place. The order is kept on the server, so every device shows the same:
in the list of mailboxes, in the choices of an account, and the first
account's inbox is the one that opens first. **Keep a copy of sent mail in
Sent**, on each card, is on for every server but Gmail's, which keeps the
copy itself; if sent mail shows up twice, turn it off. Add an account, there or on the
start page, opens a wizard. On a fresh install with no account yet, it opens
by itself after the first login.

1. **Address.** It finds out who runs the mail: a known provider, Google
   Workspace or Microsoft 365 by the domain's MX records, or else guesses
   `imap.<domain>` and `smtp.<domain>`.
2. **Password.** It says what this provider needs: for Gmail, iCloud, Yahoo,
   AOL and Fastmail the steps to an app password, with a link to the page
   where it is made; for GMX that IMAP must be turned on; for Outlook and
   Hotmail that they do not take passwords any more. Advanced shows the
   guessed servers and lets them be changed.
3. **Check.** It logs in to both servers at once and marks each with ✓ or
   ✗; for a ✗ it says what to do: an app password, another server or port,
   or STARTTLS on port 587. Nothing is stored until both work.
4. **Done.** The new account syncs at once, and the wizard shows its
   mailboxes as they arrive, then opens its inbox.

## Users

Each user has mail of their own: the accounts they add, which nobody else
sees. The admin, the first user, adds the others under Users in the menu:

- **Add user** takes a username and shows a temporary password, once, with
  Copy. Pass it on; at the first login with it, the new user chooses a
  password of their own before anything else, and then the wizard asks for
  their first mail account. Until then the list says "Password not chosen
  yet".
- **New password** makes another temporary password, for someone who forgot
  theirs, and logs them out everywhere.
- **Remove** deletes a user with their accounts and the mail stored of them
  here; nothing changes on the mail servers.

Someone who uses it alone never needs this page. More is in
[More users](setup.md#more-users).

## Updates

The admin also has **Updates** in the menu: the version that runs, the
newest release with what is new in it, and Check now. While a newer one is
out, a dot shows on their name. Where the server has the updater, Update
to … installs it: it backs up the database, HomeMail restarts, and after
about a minute the page loads the new version. Elsewhere the dialog shows
the command to run on the server; see
[Updating](setup.md#on-a-home-server).

## Installing it as an app

Over HTTPS (or on `localhost`) the interface can be installed as an app, with
its own icon on the home screen and without the browser's bars:

- **Android, Chrome, Edge:** Install as an app in the menu under your name,
  or Install app in the browser's menu.
- **iPhone, iPad:** in Safari, Share, then Add to Home Screen.

The app opens at once and also without a connection: a service worker
(`web/sw.js`) keeps a copy of the interface, asks the server first so a new
version shows straight away, and falls back to the copy when there is no
answer within three seconds. The mail itself is never kept in the browser:
requests to `/api/` always go to the server, and without a connection the
app says so. The icons are drawn by `go run ./tools/icons`.

## Notifications of new mail

Notifications in the menu under your name turns them on for this browser:
it asks for the browser's permission and sends a test notification at once.
After that, mail that arrives in INBOX shows as a notification, also when
the app is closed: the sender and the subject, or "3 new messages" with the
newest few. A click opens the message. Each account has one notification,
and mail that comes while it is still there joins it; opening the app
clears them. Mail that was read on another device before the sync found it
is not announced.

They work over HTTPS or on `localhost` (see
[Reaching it from your phone](setup.md#reaching-it-from-your-phone)):

- **Android, Chrome, Edge, Firefox:** in the browser or the installed app.
- **iPhone, iPad** (iOS 16.4 or newer): only in the app added to the Home
  Screen; Safari's tabs do not offer them.

Each browser decides on its own, so turn them on on every device that
should have them. Logging out turns them off for that browser, and Log out
on every device for all of them. If the browser was told to block them,
the menu says "blocked": allow notifications in the site settings of the
browser, then try again.

## Changing it

It is plain HTML, CSS and JavaScript in `web/`, without a build step, built
into the binary. Start the server with `WEB_DIR=web` to read the files from
disk: a change then shows on the next reload.
