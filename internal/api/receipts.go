package api

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vedranw/homemail/internal/compose"
	"github.com/vedranw/homemail/internal/store"
	"github.com/vedranw/homemail/internal/version"
)

// Read receipts (RFC 8098). A message sent with "request a read receipt"
// asks the recipients' programs to send one back; they ask their user, or
// do as set up, or ignore it (Gmail and Apple Mail do). Nothing is learnt
// behind anyone's back: no tracking pixel, here or in mail we send.

// receiptDTO is what a message says about read receipts; absent when
// nothing.
type receiptDTO struct {
	// Requested: the user sent this message asking for read receipts.
	Requested bool `json:"requested,omitempty"`
	// ReadBy are the receipts that came back for it.
	ReadBy []readerDTO `json:"read_by,omitempty"`
	// Ask is set when the sender asks the user for a receipt, not answered
	// yet: the address it would go to. The interface offers to send it.
	Ask string `json:"ask,omitempty"`
}

type readerDTO struct {
	Reader string    `json:"reader"`
	ReadAt time.Time `json:"read_at"`
}

type receiptRequest struct {
	Send bool `json:"send"` // true: send the receipt; false: do not, and stop asking
}

// noAskIn are the mailboxes in which a message's request for a receipt is
// not offered: spam uses it to learn that an address is read, and what
// is in the trash or the user's own sent mail and drafts needs no answer.
var noAskIn = []string{"junk", "trash", "sent", "drafts"}

// receiptAsk returns the address a read receipt for msg would go to, if
// the user is to be asked; "" if not, an answer aside.
func receiptAsk(msg *store.StoredMessage, a *Account, mb store.Mailbox) string {
	if msg.ReceiptTo == "" || msg.MessageID == "" || outgoing(msg, a) || slices.Contains(noAskIn, mb.Role) {
		return ""
	}
	return msg.ReceiptTo
}

// outgoing reports whether msg is mail the user sent.
func outgoing(msg *store.StoredMessage, a *Account) bool {
	return a.Self.Email != "" && strings.EqualFold(msg.From.Email, a.Self.Email)
}

// receiptInfo finds what to say about read receipts for msg, or nil.
func (h *handler) receiptInfo(ctx context.Context, msg *store.StoredMessage, a *Account, mb store.Mailbox) (*receiptDTO, error) {
	if outgoing(msg, a) {
		list, err := h.db.ReadBy(ctx, a.ID, msg.MessageID)
		if err != nil {
			return nil, err
		}
		if msg.ReceiptTo == "" && len(list) == 0 {
			return nil, nil
		}
		dto := &receiptDTO{Requested: msg.ReceiptTo != ""}
		for _, r := range list {
			dto.ReadBy = append(dto.ReadBy, readerDTO{Reader: r.Reader, ReadAt: r.ReadAt})
		}
		return dto, nil
	}

	ask := receiptAsk(msg, a, mb)
	if ask == "" {
		return nil, nil
	}
	answered, err := h.db.ReceiptAnswered(ctx, a.ID, msg.MessageID)
	if err != nil || answered {
		return nil, err
	}
	return &receiptDTO{Ask: ask}, nil
}

// answerReceipt answers POST /api/messages/:id/receipt: send the read
// receipt the message's sender asks for, or decline. Either way the user
// is not asked again, and at most one receipt goes out.
func (h *handler) answerReceipt(c *gin.Context) {
	var req receiptRequest
	if !bindJSONUpTo(c, &req, 1<<10) {
		return
	}
	msg, a, mb, ok := h.loadMessageIn(c)
	if !ok {
		return
	}
	to := receiptAsk(msg, a, mb)
	if to == "" {
		abortWithCode(c, http.StatusConflict, "no_receipt_request", "the message does not ask for a read receipt", nil)
		return
	}

	ctx := c.Request.Context()
	claimed, err := h.db.AnswerReceipt(ctx, a.ID, msg.MessageID, req.Send)
	if err != nil {
		h.internalError(c, "answer receipt", err)
		return
	}
	if !claimed {
		abortWithCode(c, http.StatusConflict, "receipt_answered", "the request for a read receipt was answered already", nil)
		return
	}
	if !req.Send {
		c.JSON(http.StatusOK, gin.H{"sent": false})
		return
	}

	raw, err := compose.BuildReceipt(compose.ReceiptDraft{
		From:              a.Self,
		To:                to,
		OriginalMessageID: msg.MessageID,
		OriginalSubject:   msg.Subject,
		OriginalDate:      msg.SentAt,
		Program:           "HomeMail " + version.String(),
	}, time.Now())
	if err == nil {
		sendCtx, cancel := context.WithTimeout(ctx, actionTimeout)
		defer cancel()
		err = a.Mailer.Send(sendCtx, a.Self.Email, []string{to}, raw)
	}
	if err != nil {
		h.log.Error("send read receipt", "err", err)
		// Not sent, so not answered: the user may try again.
		if err := h.db.ForgetReceiptAnswer(context.WithoutCancel(ctx), a.ID, msg.MessageID); err != nil {
			h.log.Error("forget receipt answer", "err", err)
		}
		abortWithCode(c, http.StatusBadGateway, "not_taken_by_server", "the mail server did not take the message", nil)
		return
	}
	h.log.Info("sent read receipt", "to", to)
	c.JSON(http.StatusOK, gin.H{"sent": true})
}
