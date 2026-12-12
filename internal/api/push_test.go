package api

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/vedranw/homemail/internal/auth"
	"github.com/vedranw/homemail/internal/push"
)

// fakeNotifications stands in for internal/notify.
type fakeNotifications struct {
	testErr error
	tested  []push.Subscription
}

func (f *fakeNotifications) Key() string { return "BServerKey" }

func (f *fakeNotifications) Test(_ context.Context, sub push.Subscription) error {
	f.tested = append(f.tested, sub)
	return f.testErr
}

// subscriptionJSON is what a browser's PushSubscription.toJSON() gives,
// with a real P-256 key, and extra JSON fields added.
func subscriptionJSON(t *testing.T, endpoint, extra string) (body string, p256dh []byte) {
	t.Helper()
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p256dh = key.PublicKey().Bytes()
	auth := make([]byte, 16)
	rand.Read(auth)
	b64 := base64.RawURLEncoding.EncodeToString
	return fmt.Sprintf(`{"endpoint":%q,"expirationTime":null,"keys":{"p256dh":%q,"auth":%q}%s}`,
		endpoint, b64(p256dh), b64(auth), extra), p256dh
}

func TestPushKey(t *testing.T) {
	rec := testEnv{notify: &fakeNotifications{}}.do(t, newRequest(http.MethodGet, "/api/push/key", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var got pushKeyResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Key != "BServerKey" {
		t.Errorf("body = %s, want the server's key", rec.Body)
	}
}

func TestSaveSubscription(t *testing.T) {
	db := &fakeStore{}
	n := &fakeNotifications{}
	body, p256dh := subscriptionJSON(t, "https://fcm.googleapis.com/fcm/send/abc", "")

	rec := testEnv{db: db, notify: n}.do(t, newRequest(http.MethodPut, "/api/push/subscription", body))

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204; body %s", rec.Code, rec.Body)
	}
	sub, ok := db.pushSubs[string(auth.HashToken(testToken))]
	if !ok || sub.Endpoint != "https://fcm.googleapis.com/fcm/send/abc" || string(sub.P256dh) != string(p256dh) || len(sub.Auth) != 16 {
		t.Errorf("saved %+v, want this browser's subscription under its login", sub)
	}
	if len(n.tested) != 0 {
		t.Errorf("sent %d test notifications without test: true", len(n.tested))
	}
}

func TestSaveSubscriptionWithTest(t *testing.T) {
	db := &fakeStore{}
	n := &fakeNotifications{}
	body, _ := subscriptionJSON(t, "https://fcm.googleapis.com/fcm/send/abc", `,"test":true`)

	rec := testEnv{db: db, notify: n}.do(t, newRequest(http.MethodPut, "/api/push/subscription", body))

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204; body %s", rec.Code, rec.Body)
	}
	if len(n.tested) != 1 || n.tested[0].Endpoint != "https://fcm.googleapis.com/fcm/send/abc" {
		t.Errorf("tested %+v, want one notification to this browser", n.tested)
	}
}

// A subscription the push service refuses is not kept, and the answer says
// what the service said.
func TestSaveSubscriptionRefusedByThePushService(t *testing.T) {
	db := &fakeStore{}
	n := &fakeNotifications{testErr: errors.New(`push to web.push.apple.com: 403 Forbidden: {"reason":"BadJwtToken"}`)}
	body, _ := subscriptionJSON(t, "https://web.push.apple.com/abc", `,"test":true`)

	rec := testEnv{db: db, notify: n}.do(t, newRequest(http.MethodPut, "/api/push/subscription", body))

	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "BadJwtToken") {
		t.Errorf("status = %d, body %s; want 502 with the service's reason", rec.Code, rec.Body)
	}
	if len(db.pushSubs) != 0 {
		t.Errorf("kept %d subscriptions, want none", len(db.pushSubs))
	}
}

func TestSaveSubscriptionRefused(t *testing.T) {
	good, _ := subscriptionJSON(t, "https://fcm.googleapis.com/fcm/send/abc", "")
	tests := []struct {
		name string
		body string
		want int
	}{
		{"http", strings.Replace(good, "https://", "http://", 1), http.StatusBadRequest},
		{"to this machine's network", strings.Replace(good, "https://fcm.googleapis.com", "ftp://192.168.1.1", 1), http.StatusBadRequest},
		{"not base64", strings.Replace(good, `"auth":"`, `"auth":"*`, 1), http.StatusBadRequest},
		{"no keys", `{"endpoint":"https://fcm.googleapis.com/fcm/send/abc"}`, http.StatusBadRequest},
		{"unknown field", strings.Replace(good, `"expirationTime"`, `"expires"`, 1), http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := &fakeStore{}
			rec := testEnv{db: db, notify: &fakeNotifications{}}.do(t, newRequest(http.MethodPut, "/api/push/subscription", tt.body))
			if rec.Code != tt.want {
				t.Errorf("status = %d, want %d; body %s", rec.Code, tt.want, rec.Body)
			}
			if len(db.pushSubs) != 0 {
				t.Errorf("kept a subscription")
			}
		})
	}
}

func TestDeleteSubscription(t *testing.T) {
	db := &fakeStore{}
	env := testEnv{db: db, notify: &fakeNotifications{}}
	body, _ := subscriptionJSON(t, "https://fcm.googleapis.com/fcm/send/abc", "")
	if rec := env.do(t, newRequest(http.MethodPut, "/api/push/subscription", body)); rec.Code != http.StatusNoContent {
		t.Fatalf("save: status = %d", rec.Code)
	}

	rec := env.do(t, newRequest(http.MethodDelete, "/api/push/subscription", ""))

	if rec.Code != http.StatusNoContent {
		t.Errorf("status = %d, want 204", rec.Code)
	}
	if len(db.pushSubs) != 0 {
		t.Errorf("%d subscriptions left, want none", len(db.pushSubs))
	}
}

func TestPushNeedsLoginAndNotifications(t *testing.T) {
	for _, path := range []string{"/api/push/key"} {
		rec := testEnv{notify: &fakeNotifications{}}.do(t, newAnonymousRequest(http.MethodGet, path, ""))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("GET %s without a login: status = %d, want 401", path, rec.Code)
		}
	}
	// A server without notifications has no such routes.
	if rec := (testEnv{}).do(t, newRequest(http.MethodGet, "/api/push/key", "")); rec.Code != http.StatusNotFound {
		t.Errorf("without notifications: status = %d, want 404", rec.Code)
	}
}
