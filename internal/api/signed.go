package api

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
)

// Inline images in a mail's HTML are loaded by the sandboxed iframe that
// shows it. That document has an opaque origin, so to the browser its
// requests come from another site, and it leaves the SameSite session cookie
// off: the images would get 401. So the HTML route writes their addresses
// with a signature, and the attachment route accepts a valid signature
// instead of a login:
//
//	/api/messages/5/attachments/1?exp=1768000000&sig=Kp3...
//
// The signature is an HMAC: a hash of what the address allows (this message,
// this attachment, until this time) mixed with a key only the server knows.
// Without the key nobody can sign another attachment or a later time.

// signedURLLifetime is how long such an address works: long enough for a
// message left open, short enough that a copied address soon stops working.
const signedURLLifetime = 12 * time.Hour

// newURLKey returns a random key for signing. It lives in memory only, so a
// server restart makes older addresses invalid; the page asks for the HTML
// again when a message is opened, so that does not show.
func newURLKey() []byte {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		panic(err) // no randomness: nothing would work
	}
	return key
}

func attachmentMAC(key []byte, messageID int64, index int, expires int64) []byte {
	mac := hmac.New(sha256.New, key)
	fmt.Fprintf(mac, "attachment %d %d %d", messageID, index, expires)
	return mac.Sum(nil)
}

// signAttachment returns the query ("exp=...&sig=...") that lets anyone with
// the address load this one attachment until expires.
func signAttachment(key []byte, messageID int64, index int, expires time.Time) string {
	exp := expires.Unix()
	q := url.Values{}
	q.Set("exp", strconv.FormatInt(exp, 10))
	q.Set("sig", base64.RawURLEncoding.EncodeToString(attachmentMAC(key, messageID, index, exp)))
	return q.Encode()
}

// validAttachmentSignature reports whether exp and sig allow this attachment
// at time now.
func validAttachmentSignature(key []byte, messageID int64, index int, exp, sig string, now time.Time) bool {
	expires, err := strconv.ParseInt(exp, 10, 64)
	if err != nil || now.Unix() > expires {
		return false
	}
	got, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil {
		return false
	}
	// hmac.Equal compares in constant time, like the password check.
	return hmac.Equal(got, attachmentMAC(key, messageID, index, expires))
}

// requireLoginOrSignature lets an attachment request through with a valid
// signature in its address, and otherwise asks for a login as everywhere.
func (h *handler) requireLoginOrSignature(c *gin.Context) {
	sig := c.Query("sig")
	if sig == "" {
		h.requireLogin(c)
		return
	}
	id, err1 := strconv.ParseInt(c.Param("id"), 10, 64)
	index, err2 := strconv.Atoi(c.Param("index"))
	if err1 != nil || err2 != nil || !validAttachmentSignature(h.urlKey, id, index, c.Query("exp"), sig, time.Now()) {
		abortWithError(c, http.StatusUnauthorized, "this link is not valid or has expired")
		return
	}
	c.Set(signedKey, true)
	c.Next()
}
