package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vedranw/homemail/internal/compose"
	"github.com/vedranw/homemail/internal/mail"
	"github.com/vedranw/homemail/internal/store"
	"github.com/vedranw/homemail/internal/unsubscribe"
)

// unsubscribeTimeout bounds one unsubscribe: a POST to the sender, or a mail.
const unsubscribeTimeout = 30 * time.Second

// The ways of unsubscribing, in newsletterDTO.UnsubscribeBy and the answer
// of POST /api/stats/unsubscribe.
const (
	byOneClick = "one_click" // the server POSTs to the sender's link
	byMail     = "mail"      // the server sends a mail to the list
	byWeb      = "web"       // the user opens the sender's page
)

// unsubscribeBy says how a newsletter with the link is unsubscribed from.
func unsubscribeBy(link string, oneClick bool) string {
	switch {
	case link == "":
		return ""
	case oneClick:
		return byOneClick
	case strings.HasPrefix(link, "mailto:"):
		return byMail
	default:
		return byWeb
	}
}

type unsubscribeRequest struct {
	Newsletter string `json:"newsletter"` // newsletterDTO.Key
}

type unsubscribeResponse struct {
	How string `json:"how"`           // one_click, mail or web
	To  string `json:"to,omitempty"`  // mail: where it went
	URL string `json:"url,omitempty"` // web: the page to open
}

// unsubscribe answers POST /api/stats/unsubscribe?account=<id> with
// {"newsletter": key}: it unsubscribes from the newsletter the way its
// newest issue offers. A one-click link (RFC 8058) is POSTed to from here;
// to a mailto link a mail goes, from the account. Both are then remembered,
// and the start page says so. A web page is only answered with: the user
// opens it, and what happens there is not known here.
func (h *handler) unsubscribe(c *gin.Context) {
	var req unsubscribeRequest
	if !bindJSON(c, &req) {
		return
	}
	if req.Newsletter == "" {
		abortWithError(c, http.StatusBadRequest, `say which: send {"newsletter": "<key>"}`)
		return
	}
	a, ok := h.statsAccount(c)
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), unsubscribeTimeout)
	defer cancel()
	link, err := h.db.NewsletterLink(ctx, a.ID, req.Newsletter)
	if errors.Is(err, store.ErrNotFound) {
		abortWithCode(c, http.StatusNotFound, "no_unsubscribe_link",
			"no counted issue of this newsletter says how to unsubscribe", nil)
		return
	}
	if err != nil {
		h.internalError(c, "get unsubscribe link", err)
		return
	}

	var resp unsubscribeResponse
	switch unsubscribeBy(link.Link, link.OneClick) {
	case byOneClick:
		if err := h.oneClick(ctx, link.Link); err != nil {
			// The error names the sender's host and its answer: worth
			// logging, and nothing of the user's.
			h.log.Warn("one-click unsubscribe", "newsletter", req.Newsletter, "err", err)
			abortWithCode(c, http.StatusBadGateway, "unsubscribe_failed",
				"the sender did not take the unsubscribe; try its page", map[string]any{"name": link.Name})
			return
		}
		resp.How = byOneClick
	case byMail:
		m, err := unsubscribe.ParseMailto(link.Link)
		if err != nil {
			abortWithCode(c, http.StatusUnprocessableEntity, "no_unsubscribe_link",
				"the newsletter's unsubscribe address cannot be used", nil)
			return
		}
		draft := compose.Draft{
			From:    a.Self,
			To:      []mail.Address{{Email: m.To}},
			Subject: m.Subject,
			Body:    m.Body,
		}
		raw, err := compose.Build(draft, time.Now())
		if err != nil {
			h.internalError(c, "build unsubscribe mail", err)
			return
		}
		if err := a.Mailer.Send(ctx, draft.From.Email, draft.Recipients(), raw); err != nil {
			h.log.Error("send unsubscribe mail", "err", err)
			abortWithCode(c, http.StatusBadGateway, "not_taken_by_server", "the mail server did not take the message", nil)
			return
		}
		resp.How, resp.To = byMail, m.To
	default:
		u, err := url.Parse(link.Link)
		if err != nil {
			abortWithCode(c, http.StatusUnprocessableEntity, "no_unsubscribe_link",
				"the newsletter's unsubscribe link cannot be used", nil)
			return
		}
		c.JSON(http.StatusOK, unsubscribeResponse{How: byWeb, URL: u.String()})
		return
	}

	if err := h.db.MarkUnsubscribed(ctx, a.ID, req.Newsletter, resp.How); err != nil {
		// Unsubscribed all the same; only the start page will not say so.
		h.log.Error("mark unsubscribed", "err", err)
	}
	h.log.Info("unsubscribed", "newsletter", req.Newsletter, "how", resp.How)
	c.JSON(http.StatusOK, resp)
}
