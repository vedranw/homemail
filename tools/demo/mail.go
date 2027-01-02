package main

import (
	"context"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/vedranw/homemail/internal/store"
)

const (
	hour = time.Hour
	day  = 24 * hour
)

// fill adds the accounts, their mailboxes and messages, calendars, and the
// counts of the start page. On a new database the personal inbox is mailbox 1 and
// Maria's message about Lisbon is message 1, which shoot.mjs opens.
func (d demo) fill(ctx context.Context) error {
	personal, err := d.account(ctx, "jane.doe@example.com", "Personal", "imap.example.com")
	if err != nil {
		return err
	}
	work, err := d.account(ctx, "jane@northwind.example", "Work", "mail.northwind.example")
	if err != nil {
		return err
	}

	const me = "Jane Doe <jane.doe@example.com>"
	inbox := []message{
		{fromName: "Maria Lopez", fromAddr: "maria.lopez@example.org", to: me, subject: "Lisbon in May: the plan", ago: 12 * time.Minute, seen: true,
			body: `Hi Jane,

I booked the flat in Alfama for 14 to 18 May, five minutes from the tram 28 stop. The itinerary is attached, with the restaurants Pedro recommended.

Day 1: arrive around noon, Castelo de São Jorge in the afternoon.
Day 2: Belém, the tower and the pastries, of course.
Day 3: a day trip to Sintra, the train leaves Rossio every 20 minutes.
Day 4: whatever we feel like.

Flights are still cheap if we book this week. Shall I go ahead?

Maria`,
			files: []file{{"lisbon-itinerary.pdf", "application/pdf", 182_000}, {"flat-alfama.jpg", "image/jpeg", 941_000}}},
		{fromName: "Tom Becker", fromAddr: "tom.becker@example.net", to: me, subject: "Re: Saturday's ride", ago: 47 * time.Minute,
			body: "Count me in. 8:00 at the bridge? I'll bring the spare tube this time."},
		{fromName: "GitHub", fromAddr: "noreply@github.example", to: me, subject: "[homemail] Release v0.1.0", ago: 2 * hour, seen: true,
			body: "A new release was published: v0.1.0."},
		{fromName: "City Library", fromAddr: "loans@library.example", to: me, subject: "Your books are due on Friday", ago: 5 * hour,
			body: "Two of your books are due on Friday. Renew them online or at the desk."},
		{fromName: "Anna Novak", fromAddr: "anna.novak@example.com", to: me, subject: "Photos from the wedding", ago: 9 * hour, seen: true, starred: true,
			body:  "Here are a few of the best ones! The rest are in the shared album.",
			files: []file{{"IMG_2041.jpg", "image/jpeg", 1_204_000}, {"IMG_2057.jpg", "image/jpeg", 1_116_000}}},
		{fromName: "The Weekly Byte", fromAddr: "news@weeklybyte.example", to: me, subject: "Issue 212: Postgres full-text search, explained", ago: 20 * hour, seen: true,
			body: "This week: how tsvector works, and why you may not need a search engine."},
		{fromName: "Dr. Patel's Office", fromAddr: "appointments@clinic.example", to: me, subject: "Appointment reminder: Tuesday 9:30", ago: day + 3*hour, seen: true,
			body: "This is a reminder of your appointment on Tuesday at 9:30."},
		{fromName: "Tom Becker", fromAddr: "tom.becker@example.net", to: me, subject: "Saturday's ride", ago: day + 6*hour, seen: true,
			body: "Anyone up for the lake loop on Saturday? About 60 km, coffee halfway."},
		{fromName: "Northwind Energy", fromAddr: "billing@northwind-energy.example", to: me, subject: "Your November bill", ago: 2*day + 2*hour, seen: true,
			body: "Your bill for November is ready.", files: []file{{"bill-november.pdf", "application/pdf", 64_000}}},
		{fromName: "Maria Lopez", fromAddr: "maria.lopez@example.org", to: me, subject: "Recipe you asked for", ago: 3*day + 4*hour, seen: true, starred: true,
			body: "Grandma's bacalhau à Brás, as promised. Don't skip the olives."},
		{fromName: "Parcel Service", fromAddr: "tracking@parcels.example", to: me, subject: "Your parcel has been delivered", ago: 4 * day, seen: true,
			body: "Your parcel was delivered to the front door at 14:12."},
		{fromName: "Sam Rivera", fromAddr: "sam.rivera@example.com", to: me, subject: "Invitation: Board game night", ago: 5 * day, seen: true,
			body: "Sam Rivera has invited you to Board game night.", invite: &boardGames},
		{fromName: "Sam Rivera", fromAddr: "sam.rivera@example.com", to: me, subject: "Board game night?", ago: 5*day + hour, seen: true,
			body: "Friday at mine? I finally got the new expansion."},
	}
	sent := []message{
		{fromName: "Jane Doe", fromAddr: "jane.doe@example.com", to: "Maria Lopez <maria.lopez@example.org>", subject: "Re: Recipe you asked for", ago: 3 * day, seen: true,
			body: "Thank you!"},
	}
	spam := []message{
		{fromName: "Prize Center", fromAddr: "winner@prize.example", to: me, subject: "You have won!!!", ago: 6 * hour, body: "Claim now."},
		{fromName: "Pharmacy", fromAddr: "deals@pills.example", to: me, subject: "Cheap deals", ago: 30 * hour, body: "Buy now."},
	}
	const at = "jane@northwind.example"
	workInbox := []message{
		{fromName: "Priya Shah", fromAddr: "priya.shah@northwind.example", to: at, subject: "Q4 roadmap review moved to Thursday", ago: 35 * time.Minute,
			body: "Same room, 10:00."},
		{fromName: "IT Service Desk", fromAddr: "it@northwind.example", to: at, subject: "Planned maintenance on Sunday", ago: 3 * hour,
			body: "The VPN will be down from 02:00 to 04:00."},
		{fromName: "Leo Martin", fromAddr: "leo.martin@northwind.example", to: at, subject: "Draft contract for Fabrikam", ago: day, seen: true,
			body:  "Please have a look before Friday.",
			files: []file{{"fabrikam-contract-v3.docx", "application/vnd.openxmlformats-officedocument.wordprocessingml.document", 88_000}}},
	}

	// A Gmail account, with labels, and another server's account.
	boxes := []struct {
		account    int64
		name, role string
		msgs       []message
	}{
		{personal, "INBOX", "inbox", inbox},
		{personal, "[Gmail]/Starred", "flagged", nil},
		{personal, "[Gmail]/Sent Mail", "sent", sent},
		{personal, "[Gmail]/Drafts", "drafts", nil},
		{personal, "[Gmail]/All Mail", "all", inbox},
		{personal, "[Gmail]/Spam", "junk", spam},
		{personal, "[Gmail]/Trash", "trash", nil},
		{personal, "Travel", "", nil},
		{personal, "Receipts", "", nil},
		{work, "INBOX", "inbox", workInbox},
		{work, "Sent", "sent", nil},
		{work, "Drafts", "drafts", nil},
		{work, "Archive", "archive", nil},
		{work, "Junk", "junk", nil},
		{work, "Trash", "trash", nil},
	}
	ids := map[string]int64{}
	for _, b := range boxes {
		id, err := d.mailbox(ctx, b.account, b.name, b.role, b.msgs)
		if err != nil {
			return err
		}
		if b.account == personal {
			ids[b.role] = id
		}
	}
	if err := d.calendars(ctx, personal); err != nil {
		return err
	}
	return d.counts(ctx, ids["all"], ids["junk"])
}

// counts makes up a month of mail for the start page of the personal
// account, which counts All Mail and Spam. The same every time.
func (d demo) counts(ctx context.Context, all, junk int64) error {
	type sender struct{ name, addr, domain string }
	people := []sender{
		{"Maria Lopez", "maria.lopez@example.org", "example.org"},
		{"Tom Becker", "tom.becker@example.net", "example.net"},
		{"Anna Novak", "anna.novak@example.com", "example.com"},
		{"Sam Rivera", "sam.rivera@example.com", "example.com"},
	}
	newsletters := []sender{
		{"The Weekly Byte", "news@weeklybyte.example", "weeklybyte.example"},
		{"Trail Runner Monthly", "hello@trailrunner.example", "trailrunner.example"},
		{"Cooking at Home", "recipes@cookingathome.example", "cookingathome.example"},
	}
	machines := []sender{
		{"GitHub", "noreply@github.example", "github.example"},
		{"Parcel Service", "tracking@parcels.example", "parcels.example"},
		{"Northwind Energy", "billing@northwind-energy.example", "northwind-energy.example"},
		{"City Library", "loans@library.example", "library.example"},
	}
	spammers := []sender{
		{"Prize Center", "winner@prize.example", "prize.example"},
		{"Pharmacy", "deals@pills.example", "pills.example"},
	}
	jane := sender{"Jane Doe", "jane.doe@example.com", "example.com"}

	rng := rand.New(rand.NewPCG(7, 11))
	pick := func(list []sender) sender { return list[rng.IntN(len(list))] }
	var inAll, inJunk []store.StatsMessage
	uid := uint32(10_000)
	add := func(list *[]store.StatsMessage, at time.Time, kind string, s sender, newsletter, seen bool) {
		uid++
		m := store.StatsMessage{UID: uid, ReceivedAt: at, MessageID: fmt.Sprintf("<count.%d@example.com>", uid), Kind: kind,
			FromName: s.name, FromAddr: s.addr, FromDomain: s.domain, Seen: seen}
		if newsletter {
			m.ListID = "news." + s.domain
			m.Unsubscribe = "https://" + s.domain + "/unsubscribe"
		}
		*list = append(*list, m)
	}
	someHoursBefore := func(t time.Time, n int) time.Time { return t.Add(-time.Duration(rng.IntN(n)) * hour) }
	for i := range 30 {
		date := d.now.Add(-time.Duration(i) * day)
		for range 2 + rng.IntN(5) {
			add(&inAll, someHoursBefore(date, 20), "person", pick(people), false, rng.IntN(5) > 0)
		}
		for range 1 + rng.IntN(4) {
			add(&inAll, someHoursBefore(date, 20), "automated", pick(machines), false, rng.IntN(2) > 0)
		}
		if i%2 == 0 {
			add(&inAll, date.Add(-3*hour), "newsletter", newsletters[i/2%len(newsletters)], true, rng.IntN(3) > 0)
		}
		for range rng.IntN(3) {
			add(&inJunk, someHoursBefore(date, 20), "spam", pick(spammers), false, false)
		}
		for range rng.IntN(3) {
			add(&inAll, someHoursBefore(date, 12), "sent", jane, false, true)
		}
	}

	for _, c := range []struct {
		mailbox int64
		msgs    []store.StatsMessage
	}{{all, inAll}, {junk, inJunk}} {
		if err := d.st.ResetStats(ctx, c.mailbox, 1); err != nil {
			return err
		}
		if err := d.st.SaveStats(ctx, c.mailbox, c.msgs); err != nil {
			return err
		}
		if err := d.st.SetStatsCounted(ctx, c.mailbox, d.now.Add(-31*day)); err != nil {
			return err
		}
	}
	return nil
}
