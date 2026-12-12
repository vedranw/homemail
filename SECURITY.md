# Security

HomeMail holds the keys to your mail: the passwords of your mail
accounts (encrypted with the server's secret key), a copy of your mail, and
the sessions that log you in. Reports of anything that could expose them are
very welcome.

## Reporting a vulnerability

Please do not open a public issue. Report it privately instead, on GitHub:
the repository's **Security** tab, then **Report a vulnerability**. Only the
maintainer sees the report, and the fix can be prepared before anyone else
learns of the problem.

Say what you found, how to reproduce it, and which version
(`homemail version`, or the bottom of the menu under your name). You will
get an answer within a week; once a fix is released, the report is
published with credit to you, unless you would rather not be named.

## Supported versions

Fixes go into the newest release only. Update to it before reporting, in
case the problem is fixed already.

## What is in scope

- The web interface and the HTTP API: logging in, sessions, the setup
  code, rate limits, the display of mail (HTML is sanitized and sandboxed,
  external images blocked).
- The storage of passwords and mail, and the secret key.
- The connections to the mail servers (IMAP, SMTP) and to push services.

The server is meant to be reached on `localhost` or through HTTPS in front
of it (see [Reaching it from your phone](docs/setup.md#reaching-it-from-your-phone)).
A problem that needs it exposed to the internet over plain HTTP is still
worth reporting, but is weighed against that.
