package api

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vedranw/homemail/internal/imap"
	"github.com/vedranw/homemail/internal/mail"
	"github.com/vedranw/homemail/internal/store"
)

// inlineImageTypes are the only attachment types the browser may show
// itself. They are plain pictures that cannot contain scripts. SVG is left
// out on purpose: it is XML and can carry JavaScript.
var inlineImageTypes = map[string]bool{
	"image/png":  true,
	"image/jpeg": true,
	"image/gif":  true,
	"image/webp": true,
}

// messageAttachment answers GET /api/messages/:id/attachments/:index with
// the content of one attachment, decoded from the raw message, or for a
// large one the sync left on the mail server, from there (see
// attachmentFromServer).
//
// Pictures are shown, so that inline images in the HTML view work; anything
// else is always downloaded and never opened by the browser, because an
// HTML or SVG attachment would otherwise run its scripts on our origin.
func (h *handler) messageAttachment(c *gin.Context) {
	index, err := strconv.Atoi(c.Param("index"))
	if err != nil || index < 0 {
		abortWithError(c, http.StatusBadRequest, "invalid attachment index")
		return
	}
	msg, a, ok := h.loadMessage(c)
	if !ok {
		return
	}
	if index >= len(msg.Attachments) {
		abortWithCode(c, http.StatusNotFound, "attachment_not_found", "attachment not found", nil)
		return
	}
	if att := msg.Attachments[index]; att.OnServer != nil {
		h.attachmentFromServer(c, a, msg.ID, index, att)
		return
	}

	raw, err := h.db.GetRaw(c.Request.Context(), msg.ID)
	if err != nil {
		h.internalError(c, "get raw message", err)
		return
	}
	// The whole message is in memory already, so holding one attachment as
	// well costs at most the size of the message.
	att, data, err := mail.AttachmentContent(bytes.NewReader(raw), index)
	if err != nil {
		h.internalError(c, "read attachment", err)
		return
	}
	c.Data(http.StatusOK, attachmentHeaders(c, att, index), data)
}

// attachmentHeaders sets the headers of an attachment answer and returns
// its Content-Type.
func attachmentHeaders(c *gin.Context, att mail.Attachment, index int) string {
	ctype := attachmentType(att.ContentType)
	disposition := "attachment"
	if inlineImageTypes[ctype] {
		disposition = "inline"
	}
	c.Header("Content-Disposition", contentDisposition(disposition, attachmentName(att, index)))
	// The sender chose the Content-Type. nosniff stops the browser from
	// guessing that a "picture" is really HTML, and the CSP keeps even a
	// wrongly opened file from running anything.
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'none'; sandbox")
	return ctype
}

const (
	// downloadTimeout bounds fetching one attachment from the mail server.
	// Gmail sends about 1 MB a second, so 25 MB, its largest, takes half a
	// minute.
	downloadTimeout = 10 * time.Minute
	// maxKeptAttachment is the largest attachment kept in the database once
	// fetched; a larger one is passed on and fetched again next time,
	// rather than held in memory whole.
	maxKeptAttachment = 64 << 20
)

// attachmentFromServer answers with an attachment the sync left on the
// mail server. Once fetched it is in the database. The first time it comes
// from the server, and is passed on to the browser as it arrives: the
// download starts after a second instead of after the whole file, and
// pictures show as they load. Then it is kept, so the next time is instant.
func (h *handler) attachmentFromServer(c *gin.Context, a *Account, messageID int64, index int, att mail.Attachment) {
	if att.OnServer.Fetched {
		data, err := h.db.AttachmentContent(c.Request.Context(), messageID, index)
		if err != nil {
			h.internalError(c, "get stored attachment", err)
			return
		}
		if data != nil {
			c.Data(http.StatusOK, attachmentHeaders(c, att, index), data)
			return
		}
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), downloadTimeout)
	defer cancel()
	connect := a.Download
	if connect == nil {
		connect = a.Connect
	}
	act, closeConn, err := connect(ctx)
	if err != nil {
		h.log.Error("connect to mail server", "err", err)
		abortWithCode(c, http.StatusBadGateway, "mail_server_unreachable", "cannot reach the mail server", nil)
		return
	}
	defer closeConn()

	// The status and headers go out with the first bytes. Until then a
	// failure can still be answered properly, with a status and a message.
	out := &firstWrite{w: c.Writer, start: func() {
		c.Header("Content-Type", attachmentHeaders(c, att, index))
		c.Status(http.StatusOK)
	}}
	kept := &upTo{max: maxKeptAttachment}
	err = act.ReadPart(ctx, messageID, att.OnServer.Part, func(r io.Reader) error {
		_, err := io.Copy(io.MultiWriter(out, kept), mail.DecodeContent(att.OnServer.Encoding, r))
		return err
	})
	switch {
	case err != nil && out.started:
		// Too late for an error answer; the browser sees the download break
		// off, and nothing is kept.
		h.log.Warn("attachment from the mail server broke off", "message", messageID, "index", index, "err", err)
		return
	case errors.Is(err, imap.ErrMessageGone), errors.Is(err, imap.ErrUIDValidityChanged), errors.Is(err, store.ErrNotFound):
		h.actionError(c, "fetch attachment", err)
		return
	case err != nil:
		h.log.Error("fetch attachment from the mail server", "message", messageID, "index", index, "err", err)
		abortWithCode(c, http.StatusBadGateway, "attachment_failed", "could not fetch the attachment from the mail server", nil)
		return
	}
	if !out.started { // an empty attachment: no write sent the headers
		out.start()
		c.Writer.WriteHeaderNow()
	}
	if !kept.full {
		if err := h.db.SetAttachmentContent(ctx, messageID, index, kept.buf.Bytes()); err != nil {
			h.log.Error("keep fetched attachment", "message", messageID, "index", index, "err", err)
		}
	}
}

// firstWrite calls start before the first byte is written to w.
type firstWrite struct {
	w       io.Writer
	start   func()
	started bool
}

func (f *firstWrite) Write(p []byte) (int, error) {
	if !f.started {
		f.started = true
		f.start()
	}
	return f.w.Write(p)
}

// upTo keeps what is written to it until max bytes; after that it keeps
// nothing more and sets full. Writing never fails, so the copy to the
// browser goes on.
type upTo struct {
	buf  bytes.Buffer
	max  int
	full bool
}

func (u *upTo) Write(p []byte) (int, error) {
	if !u.full && u.buf.Len()+len(p) <= u.max {
		u.buf.Write(p)
	} else if !u.full {
		u.full = true
		u.buf = bytes.Buffer{} // let go of what was kept
	}
	return len(p), nil
}

// attachmentType returns the media type to send: the one the mail gave, if
// it is well formed, or the neutral application/octet-stream.
func attachmentType(ctype string) string {
	mt, _, err := mime.ParseMediaType(ctype)
	if err != nil || !strings.Contains(mt, "/") {
		return "application/octet-stream"
	}
	return mt
}

// attachmentName is the file name to offer for saving. Parts without a name
// get one, and path separators are replaced so the name cannot point into
// another folder.
func attachmentName(att mail.Attachment, index int) string {
	name := strings.NewReplacer("/", "_", "\\", "_").Replace(att.Filename)
	if strings.Trim(name, ". ") == "" {
		name = "attachment-" + strconv.Itoa(index)
		if exts, _ := mime.ExtensionsByType(att.ContentType); len(exts) > 0 {
			name += exts[0]
		}
	}
	return name
}

// contentDisposition builds the header value. mime.FormatMediaType quotes the
// name, and writes one that is not plain ASCII in the form of RFC 2231,
//
//	attachment; filename*=utf-8''ra%C4%8Dun.txt
//
// so accents, quotes or line breaks cannot break the header.
func contentDisposition(disposition, filename string) string {
	if v := mime.FormatMediaType(disposition, map[string]string{"filename": filename}); v != "" {
		return v
	}
	return disposition // the name could not be encoded at all; send none
}
