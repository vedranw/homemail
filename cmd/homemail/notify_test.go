package main

import (
	"context"
	"net/url"
	"testing"

	"github.com/vedranw/homemail/internal/store"
)

// fakeKeys keeps a push key like the database does: the first one added.
type fakeKeys struct {
	key   []byte
	added int
}

func (f *fakeKeys) PushKey(context.Context) ([]byte, error) {
	if f.key == nil {
		return nil, store.ErrNotFound
	}
	return f.key, nil
}

func (f *fakeKeys) AddPushKey(_ context.Context, key []byte) error {
	f.added++
	if f.key == nil {
		f.key = key
	}
	return nil
}

func TestPushKey(t *testing.T) {
	ctx := context.Background()
	db := &fakeKeys{}

	first, err := pushKey(ctx, db)
	if err != nil {
		t.Fatalf("first start: %v", err)
	}
	again, err := pushKey(ctx, db)
	if err != nil {
		t.Fatalf("second start: %v", err)
	}
	if first.Public() != again.Public() || db.added != 1 {
		t.Errorf("second start: key %s, %d added; want the same key, made once", again.Public(), db.added)
	}
}

func TestPushContact(t *testing.T) {
	parse := func(raw ...string) []*url.URL {
		var list []*url.URL
		for _, r := range raw {
			u, err := url.Parse(r)
			if err != nil {
				t.Fatal(err)
			}
			list = append(list, u)
		}
		return list
	}
	tests := []struct {
		public []*url.URL
		want   string
	}{
		{nil, ""},
		{parse("http://192.168.1.5:8080"), ""},
		{parse("http://192.168.1.5:8080", "https://laptop.tail1234.ts.net"), "https://laptop.tail1234.ts.net"},
		{parse("https://mail.example.com:8443", "https://other.example.com"), "https://mail.example.com:8443"},
	}
	for _, tt := range tests {
		if got := pushContact(tt.public); got != tt.want {
			t.Errorf("pushContact(%v) = %q, want %q", tt.public, got, tt.want)
		}
	}
}
