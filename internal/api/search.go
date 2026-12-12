package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vedranw/homemail/internal/mail"
	"github.com/vedranw/homemail/internal/search"
	"github.com/vedranw/homemail/internal/store"
)

// snippetWidth is about how many characters of a found message's text the
// results show, around the first hit.
const snippetWidth = 160

// searchResultDTO is a message a search found: its line in a list, where it
// is, and the hits marked in its subject and in a piece of its text.
type searchResultDTO struct {
	messageSummaryDTO
	MailboxID     int64        `json:"mailbox_id"`
	Mailbox       string       `json:"mailbox"` // its name on the server
	Role          string       `json:"role"`    // inbox, sent, ..., or ""
	Account       int64        `json:"account"`
	SubjectMarked []segmentDTO `json:"subject_marked"` // the subject, in pieces, the hits marked
	Snippet       []segmentDTO `json:"snippet"`        // a piece of the text around the first hit
}

// segmentDTO is a piece of text; hit is true for the words searched for.
type segmentDTO struct {
	Text string `json:"text"`
	Hit  bool   `json:"hit,omitempty"`
}

type searchResponse struct {
	Messages   []searchResultDTO `json:"messages"`
	NextCursor *string           `json:"next_cursor"` // null on the last page
}

func toSegmentDTOs(segs []search.Segment) []segmentDTO {
	out := make([]segmentDTO, len(segs))
	for i, s := range segs {
		out[i] = segmentDTO{Text: s.Text, Hit: s.Hit}
	}
	return out
}

// searchMessages answers GET /api/search?q=...: the stored messages that
// match, newest first, in pages like a mailbox's list (limit, cursor). It
// searches every account, or with ?account=<id> one. What q may hold is
// described in the search package: words, "phrases", from:, is:unread, ...
func (h *handler) searchMessages(c *gin.Context) {
	q := search.Parse(c.Query("q"))
	if q.IsZero() {
		abortWithCode(c, http.StatusBadRequest, "empty_query", "say what to look for: q is empty", nil)
		return
	}
	limit, after, ok := pageParams(c)
	if !ok {
		return
	}
	accounts := h.myAccounts(c)
	if c.Query("account") != "" {
		a, ok := h.queryAccount(c)
		if !ok {
			return
		}
		accounts = []*Account{a}
	}
	byID := make(map[int64]*Account, len(accounts))
	ids := make([]int64, len(accounts))
	for i, a := range accounts {
		byID[a.ID] = a
		ids[i] = a.ID
	}

	// One more than the page: if it comes, there is a next page.
	found, err := h.db.Search(c.Request.Context(), ids, q, limit+1, after)
	if err != nil {
		h.internalError(c, "search", err)
		return
	}
	var next *string // null in JSON
	if len(found) > limit {
		found = found[:limit]
		cur := encodeCursor(found[len(found)-1].Cursor())
		next = &cur
	}

	resp := searchResponse{Messages: make([]searchResultDTO, len(found)), NextCursor: next}
	for i, r := range found {
		resp.Messages[i] = toSearchResultDTO(r, byID[r.AccountID], q)
	}
	c.JSON(http.StatusOK, resp)
}

func toSearchResultDTO(r store.SearchResult, a *Account, q search.Query) searchResultDTO {
	var self mail.Address
	if a != nil {
		self = a.Self
	}
	return searchResultDTO{
		messageSummaryDTO: toMessageSummaryDTO(r.MessageSummary, self),
		MailboxID:         r.MailboxID,
		Mailbox:           r.Mailbox,
		Role:              r.Role,
		Account:           r.AccountID,
		SubjectMarked:     toSegmentDTOs(q.Mark(r.Subject)),
		Snippet:           toSegmentDTOs(q.Snippet(r.Text, snippetWidth)),
	}
}

const (
	// serverSearchMax is how many messages one search on the mail servers
	// stores at most: a page of the list.
	serverSearchMax = defaultPageSize
	// serverSearchTimeout bounds it: the servers search all their mail, and
	// the messages found are downloaded.
	serverSearchTimeout = 2 * time.Minute
)

// serverSearchResponse answers POST /api/search/server.
type serverSearchResponse struct {
	Stored int  `json:"stored"` // messages found on the servers and stored now
	More   bool `json:"more"`   // more were found than stored; ask again for them
}

// searchServer answers POST /api/search/server?q=...: it asks the mail
// servers of every account (or of one, with ?account=) for the messages that
// match and are older than what the sync stored, and stores up to 50 of
// them. GET /api/search finds them afterwards; it is POST because it
// changes what is stored. An account that fails is logged and skipped; 502
// if every one fails.
func (h *handler) searchServer(c *gin.Context) {
	q := search.Parse(c.Query("q"))
	if q.IsZero() {
		abortWithCode(c, http.StatusBadRequest, "empty_query", "say what to look for: q is empty", nil)
		return
	}
	accounts := h.myAccounts(c)
	if c.Query("account") != "" {
		a, ok := h.queryAccount(c)
		if !ok {
			return
		}
		accounts = []*Account{a}
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), serverSearchTimeout)
	defer cancel()

	var (
		resp   serverSearchResponse
		failed int
		tried  int
	)
	for _, a := range accounts {
		if a.SearchServer == nil {
			continue
		}
		if resp.Stored >= serverSearchMax {
			resp.More = true
			break
		}
		tried++
		stored, more, err := a.SearchServer(ctx, q, serverSearchMax-resp.Stored)
		resp.Stored += stored
		resp.More = resp.More || more
		if err != nil {
			failed++
			h.log.Error("search the mail server", "account", a.ID, "stored", stored, "err", err)
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			break
		}
	}
	if tried > 0 && failed == tried && resp.Stored == 0 {
		abortWithCode(c, http.StatusBadGateway, "search_failed", "could not search the mail server", nil)
		return
	}
	c.JSON(http.StatusOK, resp)
}
