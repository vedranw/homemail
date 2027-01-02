package api

import (
	"slices"
	"strings"
	"time"

	"github.com/vedranw/homemail/internal/accounts"
	"github.com/vedranw/homemail/internal/actions"
	"github.com/vedranw/homemail/internal/imap"
	"github.com/vedranw/homemail/internal/mail"
	"github.com/vedranw/homemail/internal/quote"
	"github.com/vedranw/homemail/internal/stats"
	"github.com/vedranw/homemail/internal/store"
	"github.com/vedranw/homemail/internal/syncer"
)

// The types in this file are the JSON the API sends. They are separate from
// the store types on purpose: the database can change without changing what
// clients see, and internal fields (such as UIDVALIDITY) are never sent by
// accident.

type healthResponse struct {
	Status string `json:"status"`
}

type mailboxDTO struct {
	ID           int64      `json:"id"`
	Name         string     `json:"name"`
	Role         string     `json:"role"` // inbox, sent, drafts, trash, junk, all, archive, flagged, important, or ""
	Total        int        `json:"total"`
	Unread       int        `json:"unread"`
	LastSyncedAt *time.Time `json:"last_synced_at"` // null until the first sync
	// HistoryComplete is true once every message of the mailbox is stored.
	// Until then POST /api/mailboxes/:id/older fetches older ones.
	HistoryComplete bool `json:"history_complete"`
	// Color is a label's colour, such as "teal"; "" for none.
	Color string `json:"color"`
}

type mailboxesResponse struct {
	Mailboxes []mailboxDTO `json:"mailboxes"`
}

func toMailboxDTO(m store.MailboxStats) mailboxDTO {
	return mailboxDTO{
		ID:           m.ID,
		Name:         m.Name,
		Role:         m.Role,
		Total:        m.Total,
		Unread:       m.Unread,
		LastSyncedAt: optionalTime(m.LastSyncedAt),

		HistoryComplete: m.HistoryComplete,
		Color:           m.Color,
	}
}

type addressDTO struct {
	Name  string `json:"name"` // may be empty
	Email string `json:"email"`
}

// messageSummaryDTO is one message in a list. IMAP flags become booleans, so
// clients need not know names such as \Seen.
type messageSummaryDTO struct {
	ID   int64        `json:"id"`
	From addressDTO   `json:"from"`
	To   []addressDTO `json:"to"`
	// Outgoing is true for mail the user sent: it is from the user's own
	// address. All Mail, for one, holds both kinds.
	Outgoing       bool       `json:"outgoing"`
	Subject        string     `json:"subject"`
	SentAt         *time.Time `json:"sent_at"` // null if the message has no date
	Seen           bool       `json:"seen"`
	Starred        bool       `json:"starred"`
	HasAttachments bool       `json:"has_attachments"`
	ReadReceipt    bool       `json:"read_receipt"` // a read receipt came back for this mail the user sent
	// Labels are the ids of the labels the message has, mailboxes of its
	// account (see GET /api/mailboxes).
	Labels []int64 `json:"labels"`
}

type messagesResponse struct {
	Messages   []messageSummaryDTO `json:"messages"`
	NextCursor *string             `json:"next_cursor"` // null on the last page
	// EndCursor is the place after the last message of this page, also on
	// the last page: once older messages have been fetched, the list goes on
	// from there. Null for an empty page.
	EndCursor *string `json:"end_cursor"`
}

// olderResponse answers POST /api/mailboxes/:id/older.
type olderResponse struct {
	Stored   int  `json:"stored"`   // older messages now stored; 0 if none were left
	Complete bool `json:"complete"` // nothing older is left on the server
}

// toMessageSummaryDTO converts m; self is the user's own address.
func toMessageSummaryDTO(m store.MessageSummary, self mail.Address) messageSummaryDTO {
	dto := messageSummaryDTO{
		ID:             m.ID,
		From:           toAddressDTO(m.From),
		To:             toAddressDTOs(m.To),
		Outgoing:       self.Email != "" && strings.EqualFold(m.From.Email, self.Email),
		Subject:        m.Subject,
		SentAt:         optionalTime(m.SentAt),
		Seen:           slices.Contains(m.Flags, actions.FlagSeen),
		Starred:        slices.Contains(m.Flags, actions.FlagStarred),
		HasAttachments: m.HasAttachments,
		ReadReceipt:    m.ReadReceipt,
		Labels:         m.Labels,
	}
	if dto.Labels == nil {
		dto.Labels = []int64{} // [] in JSON, not null
	}
	return dto
}

// messageDTO is one whole message. The embedded summary has no JSON name, so
// its fields appear at the top level, next to the ones added here.
type messageDTO struct {
	messageSummaryDTO
	MailboxID int64        `json:"mailbox_id"`
	Account   int64        `json:"account"` // the id of the account it belongs to
	Cc        []addressDTO `json:"cc"`
	MessageID string       `json:"message_id"` // the Message-ID header, without <>
	Size      int64        `json:"size"`       // bytes of the raw message
	// SenderDomain is the domain that can be blocked to block everyone
	// where the sender is; absent if it is shared, such as gmail.com, or
	// the user's own.
	SenderDomain string `json:"sender_domain,omitempty"`
	TextBody     string `json:"text_body"` // plain text; made from the HTML if there is no text part
	HasHTML      bool   `json:"has_html"`  // the HTML version comes from its own route
	// Quote says where in TextBody the old message under a reply or a
	// forward begins, for the interface to fold it; absent if it has none.
	Quote   *quoteDTO   `json:"quote,omitempty"`
	Receipt *receiptDTO `json:"receipt,omitempty"` // read receipts asked for or come back
	// Invitation is the event the message brings, such as an invitation;
	// absent if none.
	Invitation *invitationDTO `json:"invitation,omitempty"`
	// Trackers is how many tracking pixels the HTML has. They never load,
	// not even with the images shown.
	Trackers    int             `json:"trackers,omitempty"`
	Attachments []attachmentDTO `json:"attachments"`
}

// quoteDTO is where the old message begins in a text body (see
// internal/quote).
type quoteDTO struct {
	Line int  `json:"line"` // its first line, counted from 0, lines split at "\n"
	Open bool `json:"open"` // shown open: a forward, or nothing new above it
}

// textQuote finds the old message in a text body.
func textQuote(text, subject string) *quoteDTO {
	line := quote.TextStart(text)
	if line < 0 {
		return nil
	}
	return &quoteDTO{Line: line, Open: quote.TextOpen(text, line, quote.IsForward(subject))}
}

type attachmentDTO struct {
	Index       int    `json:"index"` // position in the message, used to download it
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
	Inline      bool   `json:"inline"` // part of the HTML (e.g. a logo), not a real attachment
	// OnServer is true while the content is only on the mail server: the
	// sync left it there, and opening it fetches it first. Size is then an
	// estimate.
	OnServer bool `json:"on_server"`
}

func toMessageDTO(m *store.StoredMessage, a *Account) messageDTO {
	dto := messageDTO{
		messageSummaryDTO: toMessageSummaryDTO(m.MessageSummary, a.Self),
		MailboxID:         m.MailboxID,
		Account:           a.ID,
		Cc:                toAddressDTOs(m.Cc),
		MessageID:         m.MessageID,
		Size:              m.Size,
		TextBody:          mail.PlainText(&mail.Message{TextBody: m.TextBody, HTMLBody: m.HTMLBody}),
		HasHTML:           m.HTMLBody != "",
		Attachments:       make([]attachmentDTO, 0, len(m.Attachments)),
	}
	dto.Quote = textQuote(dto.TextBody, m.Subject)
	// The store lists attachments in the order they had in the message, so
	// the position is the index the download route expects.
	for i, a := range m.Attachments {
		dto.Attachments = append(dto.Attachments, attachmentDTO{
			Index:       i,
			Filename:    a.Filename,
			ContentType: a.ContentType,
			Size:        a.Size,
			Inline:      a.Inline,
			OnServer:    a.OnServer != nil && !a.OnServer.Fetched,
		})
	}
	return dto
}

func toAddressDTO(a mail.Address) addressDTO {
	return addressDTO{Name: a.Name, Email: a.Email}
}

// toAddressDTOs never returns nil, so an empty list is [] in JSON.
func toAddressDTOs(list []mail.Address) []addressDTO {
	out := make([]addressDTO, 0, len(list))
	for _, a := range list {
		out = append(out, toAddressDTO(a))
	}
	return out
}

// movedResponse answers a move or delete: where the message is now.
type movedResponse struct {
	ID      int64  `json:"id"`
	Mailbox string `json:"mailbox"`
}

// serverMailboxDTO is one mailbox on the mail server. IMAP marks special
// mailboxes with attributes (RFC 6154); role names the one a UI cares about,
// so it can show "Trash" or a bin icon whatever the server calls it.
type serverMailboxDTO struct {
	Name       string `json:"name"`       // what to send as "mailbox" to move there
	Role       string `json:"role"`       // inbox, sent, drafts, trash, junk, archive, all, flagged, or ""
	Selectable bool   `json:"selectable"` // false for a mere parent such as [Gmail]
}

type serverMailboxesResponse struct {
	Mailboxes []serverMailboxDTO `json:"mailboxes"`
}

func toServerMailboxDTO(b imap.MailboxInfo) serverMailboxDTO {
	return serverMailboxDTO{Name: b.Name, Role: b.Role(), Selectable: b.Selectable()}
}

// sentResponse answers a send or reply: who the message went to. For a dry
// run nothing was sent, and message holds the finished message instead.
type sentResponse struct {
	To      []addressDTO `json:"to"`
	Cc      []addressDTO `json:"cc"`
	Bcc     []addressDTO `json:"bcc,omitempty"`
	Subject string       `json:"subject"`
	// Attachments are the files sent, by name and size.
	Attachments []sentFileDTO `json:"attachments,omitempty"`
	DryRun      bool          `json:"dry_run"`
	Message     string        `json:"message,omitempty"` // the whole message, only for a dry run
	// SavedIn is the mailbox a copy was put in; "" when the account does
	// not save one (its server does, as Gmail's).
	SavedIn string `json:"saved_in,omitempty"`
	// NotSaved: the message went out, but the copy for Sent failed.
	NotSaved bool `json:"not_saved,omitempty"`
}

// sentFileDTO is a file sent with a message.
type sentFileDTO struct {
	Filename string `json:"filename"`
	Size     int    `json:"size"` // in bytes
}

// syncStatusDTO answers GET and POST /api/sync.
type syncStatusDTO struct {
	Running    bool           `json:"running"`
	StartedAt  *time.Time     `json:"started_at"`  // of the running or last sync; null if none yet
	FinishedAt *time.Time     `json:"finished_at"` // of the last finished sync; null if none yet
	Last       *syncResultDTO `json:"last"`        // what the last finished sync changed; null if none yet
	Error      *string        `json:"error"`       // null unless the last finished sync failed
}

type syncResultDTO struct {
	New     int `json:"new"`
	Updated int `json:"updated"`
	Removed int `json:"removed"`
}

func toSyncStatusDTO(s syncer.Status) syncStatusDTO {
	dto := syncStatusDTO{
		Running:    s.Running,
		StartedAt:  optionalTime(s.StartedAt),
		FinishedAt: optionalTime(s.FinishedAt),
	}
	if !s.FinishedAt.IsZero() {
		dto.Last = &syncResultDTO{New: s.Last.New, Updated: s.Last.Updated, Removed: s.Last.Removed}
	}
	if s.Err != nil {
		// The details (IMAP replies, addresses) are in the server log.
		msg := "the last sync failed; see the server log"
		dto.Error = &msg
	}
	return dto
}

// optionalTime returns nil for the zero time, which JSON shows as null, and
// the time in UTC otherwise, so every time the API sends looks the same.
func optionalTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	t = t.UTC()
	return &t
}

// statsDTO is the start page's dashboard: what arrived in a period.
type statsDTO struct {
	Since time.Time `json:"since"` // midnight in the browser's time zone; the period ends now
	// Complete is false until every message of the period is counted; the
	// numbers are too low until then.
	Complete  bool             `json:"complete"`
	CountedAt *time.Time       `json:"counted_at"` // when the mail server was last asked; null if never
	Totals    kindCountsDTO    `json:"totals"`
	Days      []statsDayDTO    `json:"days"` // every day of the period, oldest first
	Senders   []domainCountDTO `json:"senders"`
	// SpamSenders is the spam by sender domain.
	SpamSenders []domainCountDTO `json:"spam_senders"`
	Newsletters []newsletterDTO  `json:"newsletters"`
}

// kindCountsDTO is a number of messages for each kind of mail.
type kindCountsDTO struct {
	Person     int `json:"person"`
	Newsletter int `json:"newsletter"`
	Automated  int `json:"automated"`
	Spam       int `json:"spam"`
	Sent       int `json:"sent"`
}

// statsDayDTO is what arrived on one day. The counts of kindCountsDTO are
// embedded: in JSON they are fields of the day itself.
type statsDayDTO struct {
	Date string `json:"date"` // 2026-11-18
	kindCountsDTO
}

type domainCountDTO struct {
	Domain string `json:"domain"`
	Count  int    `json:"count"`
}

type newsletterDTO struct {
	Key         string `json:"key"`  // names it to POST /api/stats/unsubscribe
	Name        string `json:"name"` // the sender's name, or its address if it has none
	Address     string `json:"address"`
	Domain      string `json:"domain"`
	Unsubscribe string `json:"unsubscribe"` // an https, http or mailto link, or ""
	// UnsubscribeBy is how: one_click and mail are done by the server,
	// web is a page the user opens; "" with no link.
	UnsubscribeBy  string     `json:"unsubscribe_by"`
	UnsubscribedAt *time.Time `json:"unsubscribed_at"` // null if not done here
	Count          int        `json:"count"`
	Read           int        `json:"read"`
}

func toKindCounts(m map[string]int) kindCountsDTO {
	return kindCountsDTO{
		Person:     m[stats.Person],
		Newsletter: m[stats.Newsletter],
		Automated:  m[stats.Automated],
		Spam:       m[stats.Spam],
		Sent:       m[stats.Sent],
	}
}

func toDomainCounts(list []store.DomainCount) []domainCountDTO {
	out := make([]domainCountDTO, len(list)) // [] rather than null in JSON
	for i, d := range list {
		out[i] = domainCountDTO{Domain: d.Domain, Count: d.Count}
	}
	return out
}

func toStatsDTO(r stats.Report) statsDTO {
	dto := statsDTO{
		Since:       r.Since,
		Complete:    r.Complete,
		CountedAt:   optionalTime(r.CountedAt),
		Totals:      toKindCounts(r.Kinds),
		Days:        make([]statsDayDTO, len(r.Days)),
		Senders:     toDomainCounts(r.Senders),
		SpamSenders: toDomainCounts(r.SpamSenders),
		Newsletters: make([]newsletterDTO, len(r.Newsletters)),
	}
	for i, d := range r.Days {
		dto.Days[i] = statsDayDTO{Date: d.Date, kindCountsDTO: toKindCounts(d.Kinds)}
	}
	for i, n := range r.Newsletters {
		name := n.Name
		if name == "" {
			name = n.Address
		}
		dto.Newsletters[i] = newsletterDTO{
			Key: n.Key, Name: name, Address: n.Address, Domain: n.Domain,
			Unsubscribe:    n.Unsubscribe,
			UnsubscribeBy:  unsubscribeBy(n.Unsubscribe, n.OneClick),
			UnsubscribedAt: n.Unsubscribed,
			Count:          n.Count, Read: n.Read,
		}
	}
	return dto
}

type accountsResponse struct {
	Accounts []accountDTO `json:"accounts"`
}

// accountDTO is one mail account. The password never leaves the server.
type accountDTO struct {
	ID         int64      `json:"id"`
	Email      string     `json:"email"`
	Name       string     `json:"name"`        // "" for none
	FromConfig bool       `json:"from_config"` // set up in .env; cannot be removed here
	Servers    serversDTO `json:"servers"`
	SaveSent   bool       `json:"save_sent"` // a copy of what is sent goes into Sent
}

// serversDTO is where an account's mail is.
type serversDTO struct {
	IMAPHost     string `json:"imap_host"`
	IMAPPort     int    `json:"imap_port"`
	SMTPHost     string `json:"smtp_host"`
	SMTPPort     int    `json:"smtp_port"`
	SMTPSecurity string `json:"smtp_security"` // tls, starttls or plain
}

func toAccountDTO(a *Account) accountDTO {
	return accountDTO{
		ID:         a.ID,
		Email:      a.Email,
		Name:       a.Name,
		FromConfig: a.FromConfig,
		Servers:    toServersDTO(a.Servers),
		SaveSent:   a.SaveSent.Load(),
	}
}

func toServersDTO(s accounts.Servers) serversDTO {
	return serversDTO{
		IMAPHost:     s.IMAPHost,
		IMAPPort:     s.IMAPPort,
		SMTPHost:     s.SMTPHost,
		SMTPPort:     s.SMTPPort,
		SMTPSecurity: s.SMTPSecurity,
	}
}

// discoveryDTO is where the mail of an address probably is, and who runs it.
type discoveryDTO struct {
	Servers  serversDTO  `json:"servers"`
	Provider providerDTO `json:"provider"`
}

// providerDTO is what it takes to log in at a provider. The id is "" for one
// that is not known.
type providerDTO struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	AppPassword bool     `json:"app_password"` // its own password does not work; make an app password
	Steps       []string `json:"steps"`        // how to get a password that works
	HelpURL     string   `json:"help_url"`     // the provider's page for that; "" for none
	Unsupported bool     `json:"unsupported"`  // password logins do not work there at all
}

func toProviderDTO(p accounts.Provider) providerDTO {
	steps := p.Steps
	if steps == nil {
		steps = []string{} // [] rather than null in JSON
	}
	return providerDTO{
		ID: p.ID, Name: p.Name, AppPassword: p.AppPassword,
		Steps: steps, HelpURL: p.HelpURL, Unsupported: p.Unsupported,
	}
}

// loginFailedResponse is the 422 answer of POST /api/accounts: how the login
// went at each server.
type loginFailedResponse struct {
	Error string        `json:"error"`
	IMAP  loginCheckDTO `json:"imap"`
	SMTP  loginCheckDTO `json:"smtp"`
}

// loginCheckDTO is how the login at one server went.
type loginCheckDTO struct {
	OK bool `json:"ok"`
	// Problem says what went wrong: password, unreachable, security or
	// other; "" when it worked.
	Problem string `json:"problem"`
	Message string `json:"message"` // the error, with the server's answer
}

func toLoginCheckDTO(err error) loginCheckDTO {
	if err == nil {
		return loginCheckDTO{OK: true}
	}
	return loginCheckDTO{Problem: accounts.Problem(err), Message: err.Error()}
}
