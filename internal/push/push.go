// Package push sends Web Push messages: notifications a browser shows even
// when no page of the site is open, such as "new mail from John".
//
// The server never talks to the browser itself. Each browser has a push
// service (Google's for Chrome, Mozilla's for Firefox, Apple's for Safari),
// which keeps a connection to it open anyway. When the browser subscribes,
// it gets an address at that service, the endpoint, and gives it to us with
// a key of its own. To notify it, we POST to the endpoint (RFC 8030):
//
//   - the message is encrypted for that browser alone (RFC 8291), so the push
//     service passes it on without being able to read it;
//   - the request is signed with the server's own key (VAPID, RFC 8292). The
//     browser subscribed with its public half, so the push service accepts
//     messages for it from this server only.
//
// Everything here is the Go standard library: ECDH and ECDSA on the P-256
// curve, HKDF, AES-GCM.
package push

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Subscription is what a browser gives when it subscribes: where to send
// and the keys to encrypt with. PushSubscription.toJSON() in the browser.
type Subscription struct {
	Endpoint string // the push service's address for this browser
	P256dh   []byte // the browser's public key, an uncompressed P-256 point (65 bytes)
	Auth     []byte // a secret the browser shares with us (16 bytes)
}

// maxEndpoint bounds the endpoint's length; real ones are a few hundred
// characters.
const maxEndpoint = 2048

// Check reports what is wrong with a subscription that came from a browser.
// The endpoint must be https: the message goes over the internet, and the
// server must not be made to send requests anywhere else, such as into the
// home network.
func (s Subscription) Check() error {
	if len(s.Endpoint) > maxEndpoint {
		return errors.New("the endpoint is too long")
	}
	u, err := url.Parse(s.Endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return errors.New("the endpoint must be an https address")
	}
	if _, err := ecdh.P256().NewPublicKey(s.P256dh); err != nil {
		return errors.New("p256dh is not a P-256 public key")
	}
	if len(s.Auth) != 16 {
		return errors.New("auth must be 16 bytes")
	}
	return nil
}

// Key is the server's own key pair (VAPID). It is made once and kept in the
// database: every subscription is bound to its public half, so a new key
// would silence every browser that subscribed with the old one.
type Key struct {
	private *ecdsa.PrivateKey
	public  []byte // uncompressed point, 65 bytes
}

// NewKey makes a new random key pair.
func NewKey() (*Key, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("make push key: %w", err)
	}
	return keyOf(priv)
}

// ParseKey reads a key that Bytes returned.
func ParseKey(raw []byte) (*Key, error) {
	priv, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), raw)
	if err != nil {
		return nil, fmt.Errorf("read push key: %w", err)
	}
	return keyOf(priv)
}

func keyOf(priv *ecdsa.PrivateKey) (*Key, error) {
	public, err := priv.PublicKey.Bytes()
	if err != nil {
		return nil, fmt.Errorf("push key: %w", err)
	}
	return &Key{private: priv, public: public}, nil
}

// Bytes returns the private key (32 bytes), for keeping it.
func (k *Key) Bytes() []byte {
	b, err := k.private.Bytes()
	if err != nil {
		panic(err) // only for a key of another curve, which keyOf never makes
	}
	return b
}

// Public returns the public key as the browser wants it for
// PushManager.subscribe (applicationServerKey): base64url, unpadded.
func (k *Key) Public() string {
	return b64.EncodeToString(k.public)
}

// b64 is base64url without padding, the encoding of everything in Web Push.
var b64 = base64.RawURLEncoding

// DecodeKey decodes a key as the browser sends it: base64url, with or
// without the padding.
func DecodeKey(s string) ([]byte, error) {
	return b64.DecodeString(strings.TrimRight(s, "="))
}

// Message is one push.
type Message struct {
	Payload []byte // what the service worker gets, here JSON; at most MaxPayload bytes
	// Topic, if not empty, replaces a message with the same topic that the
	// push service still holds for a browser that is offline: it gets only
	// the latest. At most 32 characters of base64url (letters, digits, - and _).
	Topic string
	// TTL is how long the push service keeps the message for a browser that
	// is offline. Zero means it is dropped if it cannot be delivered at once.
	TTL time.Duration
	// Urgency is "very-low", "low", "normal" or "high". "high" wakes a phone
	// that saves its battery; empty means "normal".
	Urgency string
}

// MaxPayload is the most a payload may hold. Push services take bodies of
// up to 4096 bytes, and encryption adds 86 bytes in front (the header) and
// 17 after (a delimiter and the tag of AES-GCM).
const MaxPayload = 4096 - headerLen - 1 - 16

// ErrGone is returned when the push service says the subscription no longer
// exists: the browser unsubscribed, or the user took the permission back.
// Delete it; it will never work again.
var ErrGone = errors.New("the subscription is gone")

// ErrTooLarge is returned for a payload over MaxPayload.
var ErrTooLarge = errors.New("the push message is too large")

// Sender sends pushes, signed with one key. It is safe for concurrent use.
type Sender struct {
	key     *Key
	contact string // for VAPID's "sub": how the push service can reach whoever runs the server
	client  *http.Client
	now     func() time.Time
}

// New returns a Sender that signs with key. contact is a mailto: or https:
// address the push services may use to reach whoever runs this server, sent
// with every push; empty for none. Apple's service refuses pushes without
// one.
func New(key *Key, contact string) *Sender {
	return &Sender{key: key, contact: contact, client: publicClient(), now: time.Now}
}

// Key returns the key the Sender signs with.
func (s *Sender) Key() *Key {
	return s.key
}

// Send delivers one message to one browser. It returns ErrGone if the
// subscription is no more, and another error if the push service refused
// the message or could not be reached.
func (s *Sender) Send(ctx context.Context, sub Subscription, msg Message) error {
	if len(msg.Payload) > MaxPayload {
		return ErrTooLarge
	}
	body, err := Encrypt(msg.Payload, sub)
	if err != nil {
		return err
	}
	auth, err := s.authorization(sub.Endpoint)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.Endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("push request: %w", err)
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Content-Encoding", "aes128gcm") // RFC 8188, the encryption below
	req.Header.Set("TTL", strconv.Itoa(int(msg.TTL.Seconds())))
	req.Header.Set("Authorization", auth)
	if msg.Urgency != "" {
		req.Header.Set("Urgency", msg.Urgency)
	}
	if msg.Topic != "" {
		req.Header.Set("Topic", msg.Topic)
	}

	resp, err := s.client.Do(req)
	if err != nil {
		// Do's error starts with the whole address, which identifies the
		// browser; what went wrong is inside it.
		var withURL *url.Error
		if errors.As(err, &withURL) {
			err = withURL.Err
		}
		return fmt.Errorf("push to %s: %w", host(sub.Endpoint), err)
	}
	defer resp.Body.Close()
	// What the service says, for the log when it refuses; it is short.
	said, _ := io.ReadAll(io.LimitReader(resp.Body, 512))

	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300: // 201 Created: it took the message
		return nil
	case resp.StatusCode == http.StatusNotFound, resp.StatusCode == http.StatusGone:
		return ErrGone
	default:
		return fmt.Errorf("push to %s: %s: %s", host(sub.Endpoint), resp.Status, strings.TrimSpace(string(said)))
	}
}

// host is the endpoint's host name, for errors: the rest of the address
// identifies the browser and does not belong in a log.
func host(endpoint string) string {
	if u, err := url.Parse(endpoint); err == nil {
		return u.Hostname()
	}
	return "the push service"
}

// vapidLifetime is how long a signature is valid. RFC 8292 allows up to a day.
const vapidLifetime = 12 * time.Hour

// authorization signs a JSON Web Token (JWT) for the push service of the
// endpoint and returns the Authorization header: "vapid t=<token>,
// k=<public key>". The token says: for this push service (aud), valid until
// (exp), from (sub). The service checks the signature against the public
// key, which must be the one the browser subscribed with.
func (s *Sender) authorization(endpoint string) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", fmt.Errorf("push endpoint: %w", err)
	}
	claims, err := json.Marshal(struct {
		Aud string `json:"aud"`
		Exp int64  `json:"exp"`
		Sub string `json:"sub,omitempty"`
	}{
		Aud: u.Scheme + "://" + u.Host,
		Exp: s.now().Add(vapidLifetime).Unix(),
		Sub: s.contact,
	})
	if err != nil {
		return "", err
	}

	// A JWT is three parts in base64url, joined with dots: a header that
	// names the algorithm, the claims, and the signature of the first two.
	// ES256 is ECDSA on P-256 over SHA-256, with the signature as r and s
	// side by side, 32 bytes each.
	signed := b64.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`)) + "." + b64.EncodeToString(claims)
	digest := sha256.Sum256([]byte(signed))
	r, sv, err := ecdsa.Sign(rand.Reader, s.key.private, digest[:])
	if err != nil {
		return "", fmt.Errorf("sign push: %w", err)
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	sv.FillBytes(sig[32:])

	return "vapid t=" + signed + "." + b64.EncodeToString(sig) + ", k=" + s.key.Public(), nil
}

// recordSize is the largest record the encrypted body may hold. A push
// message is always one record, so this only has to be larger than it.
const recordSize = 4096

// headerLen is the length of what comes before the encrypted record: salt
// (16), record size (4), key length (1) and our public key (65).
const headerLen = 16 + 4 + 1 + 65

// Encrypt encrypts plain for one browser, as RFC 8291 says, in the
// aes128gcm content encoding of RFC 8188. Every call uses a new random key
// pair and salt, so the same text never encrypts the same way twice.
func Encrypt(plain []byte, sub Subscription) ([]byte, error) {
	ours, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("push encryption: %w", err)
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, fmt.Errorf("push encryption: %w", err)
	}
	return encrypt(plain, sub, ours, salt)
}

// encrypt is Encrypt with the key pair and salt given, so that a test can
// compare with the example of RFC 8291.
func encrypt(plain []byte, sub Subscription, ours *ecdh.PrivateKey, salt []byte) ([]byte, error) {
	theirs, err := ecdh.P256().NewPublicKey(sub.P256dh)
	if err != nil {
		return nil, fmt.Errorf("push encryption: the browser's key: %w", err)
	}
	// ECDH: our private key with their public key gives the same secret as
	// their private key with our public key. The browser gets our public key
	// in the header and so finds the secret; nobody else can.
	shared, err := ours.ECDH(theirs)
	if err != nil {
		return nil, fmt.Errorf("push encryption: %w", err)
	}
	ourPublic := ours.PublicKey().Bytes()

	// HKDF turns secrets into keys. First the shared secret is mixed with the
	// browser's auth secret, so that knowing the browser's public key alone
	// is not enough...
	info := "WebPush: info\x00" + string(sub.P256dh) + string(ourPublic)
	ikm, err := hkdf.Key(sha256.New, shared, sub.Auth, info, 32)
	if err != nil {
		return nil, err
	}
	// ...then a key for AES-128-GCM and a nonce are made from it, with the
	// random salt.
	cek, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}

	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	// The header says how to decrypt: salt, record size, and our public key.
	out := make([]byte, 0, headerLen+len(plain)+1+gcm.Overhead())
	out = append(out, salt...)
	out = binary.BigEndian.AppendUint32(out, recordSize)
	out = append(out, byte(len(ourPublic)))
	out = append(out, ourPublic...)
	// The record: the text and 0x02, which marks the last record (and only
	// one), sealed by AES-GCM, which adds a 16-byte tag so that any change on
	// the way is noticed.
	record := append(append([]byte{}, plain...), 2)
	return gcm.Seal(out, nonce, record, nil), nil
}
