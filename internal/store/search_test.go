package store

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/vedranw/homemail/internal/mail"
	"github.com/vedranw/homemail/internal/search"
)

func TestSearch(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	accountID, err := s.UpsertAccount(ctx, "me@example.com", "imap.example.com")
	if err != nil {
		t.Fatal(err)
	}
	box := func(name, role string) int64 {
		mb, err := s.UpsertMailbox(ctx, accountID, name)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetMailboxRole(ctx, accountID, name, role); err != nil {
			t.Fatal(err)
		}
		return mb.ID
	}
	inbox, all, sent := box("INBOX", "inbox"), box("[Gmail]/All Mail", "all"), box("[Gmail]/Sent Mail", "sent")
	trash, important := box("[Gmail]/Trash", "trash"), box("[Gmail]/Important", "important")
	other, err := s.UpsertAccount(ctx, "john@other.example", "imap.other.example")
	if err != nil {
		t.Fatal(err)
	}
	otherInbox, err := s.UpsertMailbox(ctx, other, "INBOX")
	if err != nil {
		t.Fatal(err)
	}

	day := func(d int) time.Time { return time.Date(2026, 11, d, 9, 0, 0, 0, time.UTC) }
	save := func(mailboxID int64, uid uint32, flags []string, m mail.Message) {
		t.Helper()
		if _, err := s.SaveMessage(ctx, mailboxID, uid, []byte("x"), flags, &m, ServerFacts{}); err != nil {
			t.Fatal(err)
		}
	}
	shop := []mail.Address{{Name: "Shop", Email: "news@shop.example"}}
	jane := []mail.Address{{Name: "Jane Smith", Email: "jane@work.example"}}
	me := []mail.Address{{Email: "me@example.com"}}

	// A bill from the shop, in INBOX and, as at Gmail, in All Mail too.
	bill := mail.Message{MessageID: "bill@shop", From: shop, To: me, Date: day(3), Subject: "Your café bill for November",
		HTMLBody:    "<style>p{color:red}</style><p>The bill is in the <b>attachment</b>.</p>",
		Attachments: []mail.Attachment{{Filename: "bill.pdf", ContentType: "application/pdf", Size: 10}}}
	save(inbox, 1, []string{`\Seen`}, bill)
	save(all, 101, []string{`\Seen`}, bill)
	// Jane's message, archived: only in All Mail. Unread and starred.
	save(all, 102, []string{`\Flagged`}, mail.Message{MessageID: "jane@work", From: jane, To: me, Date: day(5),
		Subject: "Offer", TextBody: "Here is the offer for the crème brûlée, a naïve approach."})
	// Sent by me to Jane.
	save(sent, 1, []string{`\Seen`}, mail.Message{MessageID: "reply@me", From: me, To: jane, Date: day(6),
		Subject: "Re: Offer", TextBody: "Thanks for the offer."})
	// Spam-like newsletter without a Message-ID, twice: both count.
	save(inbox, 2, nil, mail.Message{From: shop, To: me, Date: day(7), Subject: "Sale", TextBody: "Discount on everything."})
	save(inbox, 3, nil, mail.Message{From: shop, To: me, Date: day(8), Subject: "Sale", TextBody: "Discount again."})
	// Jane's message is also in Important: All Mail still loses, Important
	// wins over it, but a real mailbox would win over Important.
	save(important, 1, []string{`\Flagged`}, mail.Message{MessageID: "jane@work", From: jane, To: me, Date: day(5),
		Subject: "Offer", TextBody: "Here is the offer for the crème brûlée, a naïve approach."})
	// A thrown-away bill: found only with in:trash.
	save(trash, 1, nil, mail.Message{MessageID: "old-bill@shop", From: shop, Date: day(2), Subject: "Old café bill"})
	// Another account's message, about the café too.
	save(otherInbox.ID, 1, nil, mail.Message{MessageID: "x@other", From: shop, Date: day(9), Subject: "Café"})

	both := []int64{accountID, other}
	find := func(accounts []int64, q string) []string {
		t.Helper()
		list, err := s.Search(ctx, accounts, search.Parse(q), 50, Cursor{})
		if err != nil {
			t.Fatalf("Search(%q): %v", q, err)
		}
		var subjects []string
		for _, r := range list {
			subjects = append(subjects, r.Subject+" @"+r.Mailbox)
		}
		return subjects
	}

	tests := []struct {
		q        string
		accounts []int64
		want     []string // newest first
	}{
		// Without accents, by the start of a word, in the HTML-only body.
		{"cafe", []int64{accountID}, []string{"Your café bill for November @INBOX"}},
		{"attachm", []int64{accountID}, []string{"Your café bill for November @INBOX"}},
		{"cafe", both, []string{"Café @INBOX", "Your café bill for November @INBOX"}},
		// The style block is not text.
		{"color", both, nil},
		{"creme", both, []string{"Offer @[Gmail]/Important"}},
		{`"naive approach"`, both, []string{"Offer @[Gmail]/Important"}},
		{`"approach naive"`, both, nil},
		{"from:jane", both, []string{"Offer @[Gmail]/Important"}},
		{"to:jane", both, []string{"Re: Offer @[Gmail]/Sent Mail"}},
		{"jane", both, []string{"Re: Offer @[Gmail]/Sent Mail", "Offer @[Gmail]/Important"}},
		{"from:shop.example subject:sale", both, []string{"Sale @INBOX", "Sale @INBOX"}},
		{"offe -thanks", both, []string{"Offer @[Gmail]/Important"}},
		{"has:attachment", both, []string{"Your café bill for November @INBOX"}},
		{"is:starred", both, []string{"Offer @[Gmail]/Important"}},
		{"is:unread in:inbox", []int64{accountID}, []string{"Sale @INBOX", "Sale @INBOX"}},
		{"in:sent", both, []string{"Re: Offer @[Gmail]/Sent Mail"}},
		{"in:all mail", both, nil},
		{"in:all cafe", both, []string{"Your café bill for November @[Gmail]/All Mail"}},
		{"in:trash cafe", both, []string{"Old café bill @[Gmail]/Trash"}},
		{"in:all offer", both, []string{"Offer @[Gmail]/All Mail"}},
		{"after:2026-11-06 before:2026-11-08", both, []string{"Sale @INBOX", "Re: Offer @[Gmail]/Sent Mail"}},
		{"nothing-like-this", both, nil},
	}
	for _, tt := range tests {
		if got := find(tt.accounts, tt.q); !slices.Equal(got, tt.want) {
			t.Errorf("search %q =\n %q\nwant\n %q", tt.q, got, tt.want)
		}
	}

	// The text for a snippet: from the HTML when there is no plain text.
	list, err := s.Search(ctx, both, search.Parse("attachment"), 5, Cursor{})
	if err != nil || len(list) != 1 {
		t.Fatalf("Search = %v, %v", list, err)
	}
	if got := list[0].Text; got != "The bill is in the attachment." {
		t.Errorf("text = %q, want the HTML's text without the style", got)
	}

	// Pages: two at a time, newest first, nothing twice.
	var seen []int64
	cursor := Cursor{}
	for {
		page, err := s.Search(ctx, both, search.Parse(""), 2, cursor)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			break
		}
		for _, r := range page {
			seen = append(seen, r.ID)
		}
		cursor = page[len(page)-1].Cursor()
	}
	if len(seen) != 6 { // bill once, Jane's, the reply, two Sale, the other account's
		t.Errorf("all messages, in pages: %d, want 6", len(seen))
	}
	sorted := slices.Clone(seen)
	slices.Sort(sorted)
	if len(slices.Compact(sorted)) != len(seen) {
		t.Errorf("a message came twice: %v", seen)
	}
}
