// Package mail parses raw RFC 5322 / MIME messages into plain Go values.
package mail

import "time"

// Message is a parsed mail. Fields that are missing or malformed in the raw
// message are left empty rather than failing the whole parse.
type Message struct {
	MessageID   string
	Date        time.Time // zero if the Date header is missing or invalid
	From        []Address
	ReplyTo     []Address // where replies should go, if different from From
	To          []Address
	Cc          []Address
	Subject     string
	InReplyTo   string   // id of the message this one answers, without angle brackets
	References  []string // ids of the earlier messages in the thread, oldest first
	TextBody    string   // first text/plain part
	HTMLBody    string   // first text/html part
	Attachments []Attachment

	// ReceiptTo is the address of Disposition-Notification-To: the sender
	// asks to be told when the message is read (RFC 8098). "" if not.
	ReceiptTo string
	// Receipt is set when the message is such a notice, a read receipt
	// for a message sent earlier.
	Receipt *Receipt
}

// Receipt is what a read receipt (RFC 8098, a part of type
// message/disposition-notification) says.
type Receipt struct {
	OriginalMessageID string // the message it is about, without < >
	// Disposition is what happened to it: "displayed" (it was shown),
	// "deleted" (deleted unread), "dispatched" or "processed". Lower case.
	Disposition string
	Recipient   string // the address it was delivered to (Final-Recipient)
}

// Address is a mailbox: an optional display name and an e-mail address.
type Address struct {
	Name  string
	Email string
}

// String formats the address as "Name <email>", or just the email without a name.
func (a Address) String() string {
	if a.Name == "" {
		return a.Email
	}
	return a.Name + " <" + a.Email + ">"
}

// Attachment describes a non-text part. Only metadata is kept, not the content.
type Attachment struct {
	Filename    string // may be empty for inline parts without a name
	ContentType string // e.g. "application/pdf"
	Size        int64  // decoded size in bytes; estimated when OnServer is set
	Inline      bool   // true for parts embedded in the body, e.g. images
	ContentID   string // identifies an inline part, without angle brackets
	// OnServer is set when the content was left on the mail server and the
	// part in the message is empty; see OmittedHeader.
	OnServer *ServerPart
}
