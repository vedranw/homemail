package api

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vedranw/homemail/internal/compose"
	"github.com/vedranw/homemail/internal/mail"
	"github.com/vedranw/homemail/internal/sender"
)

// maxSendBody bounds the body of a send or a reply: the files, as many as
// compose.MaxAttachments, in base64, which turns every 3 bytes into 4, and
// the rest of the request.
const maxSendBody = compose.MaxAttachments/3*4 + maxJSONBody

// attachmentRequest is a file sent with a message. JSON carries bytes in
// base64, so data is the file's content in base64.
type attachmentRequest struct {
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"` // such as "application/pdf"; "" if not known
	Data        []byte `json:"data"`
}

// sendRequest is the body of POST /api/send. The address fields are what a
// user types into a To field: "a@example.com, John Doe <john.doe@example.org>".
type sendRequest struct {
	Account int64  `json:"account"` // the account to send from; 0 for the first, from .env
	To      string `json:"to"`
	Cc      string `json:"cc"`
	Bcc     string `json:"bcc"` // also sent to, without the others seeing it
	Subject string `json:"subject"`
	Body    string `json:"body"`    // plain text
	DryRun  bool   `json:"dry_run"` // build the message and show it, but do not send it
	// ReadReceipt asks the recipients for a read receipt.
	ReadReceipt bool `json:"read_receipt"`

	Attachments []attachmentRequest `json:"attachments"`
}

// replyRequest is the body of POST /api/messages/:id/reply.
type replyRequest struct {
	Body   string `json:"body"`    // the answer; the original is quoted below it
	All    bool   `json:"all"`     // also write to the other recipients of the original
	DryRun bool   `json:"dry_run"` // build the message and show it, but do not send it
	// ReadReceipt asks the recipients for a read receipt.
	ReadReceipt bool `json:"read_receipt"`

	Attachments []attachmentRequest `json:"attachments"`
}

// send answers POST /api/send by sending a new plain-text message, with
// files if any, from the user's own address in the chosen account.
func (h *handler) send(c *gin.Context) {
	var req sendRequest
	if !bindJSONUpTo(c, &req, maxSendBody) {
		return
	}
	var a *Account
	if req.Account == 0 {
		list := h.myAccounts(c)
		if len(list) == 0 {
			abortWithCode(c, http.StatusNotFound, "no_account", "no account", nil)
			return
		}
		a = list[0]
	} else if a, _ = h.myAccount(c, req.Account); a == nil {
		abortWithError(c, http.StatusBadRequest, "account: no such account")
		return
	}
	to, err := mail.ParseAddressList(req.To)
	if err != nil {
		abortWithCode(c, http.StatusBadRequest, "bad_to", "to: "+err.Error(), map[string]any{"reason": err.Error()})
		return
	}
	if len(to) == 0 {
		abortWithCode(c, http.StatusBadRequest, "to_required", `to is required, e.g. "john.doe@example.com"`, nil)
		return
	}
	cc, err := mail.ParseAddressList(req.Cc)
	if err != nil {
		abortWithCode(c, http.StatusBadRequest, "bad_cc", "cc: "+err.Error(), map[string]any{"reason": err.Error()})
		return
	}
	bcc, err := mail.ParseAddressList(req.Bcc)
	if err != nil {
		abortWithCode(c, http.StatusBadRequest, "bad_bcc", "bcc: "+err.Error(), map[string]any{"reason": err.Error()})
		return
	}
	if strings.TrimSpace(req.Subject) == "" {
		abortWithCode(c, http.StatusBadRequest, "subject_required", "subject is required", nil)
		return
	}
	files, ok := toAttachments(c, req.Attachments)
	if !ok {
		return
	}

	h.deliver(c, a, compose.Draft{
		From:        a.Self,
		To:          to,
		Cc:          cc,
		Bcc:         bcc,
		Subject:     req.Subject,
		Body:        req.Body,
		Attachments: files,
		ReadReceipt: req.ReadReceipt,
	}, req.DryRun)
}

// toAttachments turns the files of a request into attachments. If they are
// too large together it answers 413 and returns false.
func toAttachments(c *gin.Context, list []attachmentRequest) ([]compose.Attachment, bool) {
	total := 0
	out := make([]compose.Attachment, 0, len(list))
	for _, a := range list {
		total += len(a.Data)
		out = append(out, compose.Attachment{Filename: a.Filename, ContentType: a.ContentType, Data: a.Data})
	}
	if total > compose.MaxAttachments {
		abortWithCode(c, http.StatusRequestEntityTooLarge, "files_too_large", "the files are too large together: at most 25 MB", nil)
		return nil, false
	}
	return out, true
}

// reply answers POST /api/messages/:id/reply by sending an answer to the
// message: to its Reply-To or sender, with "Re:" and the original quoted,
// in the same thread.
func (h *handler) reply(c *gin.Context) {
	var req replyRequest
	if !bindJSONUpTo(c, &req, maxSendBody) {
		return
	}
	// A file alone can be the answer.
	if strings.TrimSpace(req.Body) == "" && len(req.Attachments) == 0 {
		abortWithCode(c, http.StatusBadRequest, "body_required", "body is required: write the answer", nil)
		return
	}
	files, ok := toAttachments(c, req.Attachments)
	if !ok {
		return
	}
	// The answer goes out from the account the message came to.
	msg, a, ok := h.loadMessage(c)
	if !ok {
		return
	}

	// The stored columns lack Reply-To and References, so the reply is built
	// from the original message, parsed again.
	raw, err := h.db.GetRaw(c.Request.Context(), msg.ID)
	if err != nil {
		h.internalError(c, "get raw message", err)
		return
	}
	orig, err := mail.Parse(bytes.NewReader(raw))
	if orig == nil { // parsing is best effort; a partly readable original is fine
		h.internalError(c, "parse message to reply to", err)
		return
	}

	draft, err := compose.Reply(orig, a.Self, req.Body, req.All)
	if errors.Is(err, compose.ErrNoReplyAddress) {
		abortWithCode(c, http.StatusConflict, "nobody_to_reply", "the message names nobody to reply to", nil)
		return
	}
	if err != nil {
		h.internalError(c, "compose reply", err)
		return
	}
	draft.Attachments = files
	draft.ReadReceipt = req.ReadReceipt
	h.deliver(c, a, draft, req.DryRun)
}

// deliver builds the message and sends it through the account's SMTP
// server, or for a dry run only shows it.
func (h *handler) deliver(c *gin.Context, a *Account, draft compose.Draft, dryRun bool) {
	now := time.Now()
	raw, err := compose.Build(draft, now)
	if err != nil {
		h.internalError(c, "build message", err)
		return
	}

	resp := sentResponse{
		To:      toAddressDTOs(draft.To),
		Cc:      toAddressDTOs(draft.Cc),
		Subject: draft.Subject,
		DryRun:  dryRun,
	}
	if len(draft.Bcc) > 0 {
		resp.Bcc = toAddressDTOs(draft.Bcc)
	}
	for _, f := range draft.Attachments {
		resp.Attachments = append(resp.Attachments, sentFileDTO{Filename: f.Filename, Size: len(f.Data)})
	}
	if dryRun {
		resp.Message = string(raw)
		c.JSON(http.StatusOK, resp)
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), sendTimeout(len(raw)))
	defer cancel()
	if err := a.Mailer.Send(ctx, draft.From.Email, draft.Recipients(), raw); err != nil {
		// The SMTP server's reply can say why, but it may also echo our own
		// details, so it goes to the log and the client gets a summary.
		h.log.Error("send message", "err", err)
		switch {
		case errors.Is(err, sender.ErrTooLarge):
			abortWithCode(c, http.StatusRequestEntityTooLarge, "too_large_for_server",
				"the message is too large for the mail server: send smaller or fewer files", nil)
		case errors.Is(err, sender.ErrRefused):
			abortWithCode(c, http.StatusUnprocessableEntity, "refused_by_server",
				"the mail server refused the message; it may block one of the files, such as a program or an archive with one", nil)
		default:
			abortWithCode(c, http.StatusBadGateway, "not_taken_by_server", "the mail server did not take the message", nil)
		}
		return
	}
	h.log.Info("sent message", "to", strings.Join(draft.Recipients(), ", "))
	if a.SaveSent.Load() {
		resp.SavedIn, err = h.saveSent(c.Request.Context(), a, compose.WithBcc(raw, draft.Bcc), now)
		if err != nil {
			// It is out, and must not be sent again: this is a warning.
			h.log.Warn("save sent message in Sent", "err", err)
			resp.NotSaved = true
		}
	}
	// The copy in Sent, ours or the server's, shows in the list soon.
	if a.Sync != nil {
		a.Sync.Start()
	}
	c.JSON(http.StatusOK, resp)
}

// saveSent puts the copy of a message sent into the account's Sent
// mailbox. Closing the page does not stop it: the message is out already.
func (h *handler) saveSent(ctx context.Context, a *Account, msg []byte, date time.Time) (string, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sendTimeout(len(msg)))
	defer cancel()
	act, release, err := a.Connect(ctx)
	if err != nil {
		return "", err
	}
	defer release()
	return act.SaveSent(ctx, msg, date)
}

// sendTimeout bounds sending a message of size bytes: as long as the other
// actions, plus a second for every 100 KiB, so that a slow upload of large
// files is not cut off. The largest message, about 34 MB, gets 6 minutes.
func sendTimeout(size int) time.Duration {
	return actionTimeout + time.Duration(size/(100<<10))*time.Second
}
