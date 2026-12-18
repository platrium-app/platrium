package ticket

import (
	"errors"
	"strings"
	"testing"
	"time"
)

type claims struct {
	File string `json:"f"`
	N    int    `json:"n"`
}

func TestSealOpenRoundTrip(t *testing.T) {
	s := NewSigner("secret")
	tok, err := s.Seal(KindDownload, time.Minute, claims{File: "abc", N: 7})
	if err != nil {
		t.Fatal(err)
	}
	var got claims
	if err := s.Open(KindDownload, tok, &got); err != nil || got != (claims{"abc", 7}) {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestTicketsCannotBeForgedOrMisused(t *testing.T) {
	s := NewSigner("secret")
	tok, _ := s.Seal(KindUpload, time.Minute, claims{File: "abc"})
	var c claims

	if err := s.Open(KindDownload, tok, &c); !errors.Is(err, ErrInvalid) {
		t.Errorf("an upload ticket must not open as a download ticket: %v", err)
	}
	if err := NewSigner("other").Open(KindUpload, tok, &c); !errors.Is(err, ErrInvalid) {
		t.Errorf("a ticket signed with another key: %v", err)
	}

	parts := strings.Split(tok, ".")
	forged := parts[0] + "." + b64.EncodeToString([]byte(`{"k":"upl","x":9999999999,"c":{"f":"victim"}}`)) + "." + parts[2]
	if err := s.Open(KindUpload, forged, &c); !errors.Is(err, ErrInvalid) {
		t.Errorf("a tampered payload: %v", err)
	}
	for _, bad := range []string{"", "x", "v1.a.b", "v2." + parts[1] + "." + parts[2], tok + "x", strings.Repeat("a", 5000)} {
		if err := s.Open(KindUpload, bad, &c); !errors.Is(err, ErrInvalid) {
			t.Errorf("malformed token %.20q: %v", bad, err)
		}
	}
}

func TestExpiryAndRefreshGrace(t *testing.T) {
	s := NewSigner("secret")
	tok, _ := s.Seal(KindDownload, -time.Hour, claims{File: "abc"})
	var c claims
	if err := s.Open(KindDownload, tok, &c); !errors.Is(err, ErrExpired) {
		t.Fatalf("expired: %v", err)
	}
	if err := s.OpenExpired(KindDownload, tok, &c, 2*time.Hour); err != nil || c.File != "abc" {
		t.Errorf("within grace: %+v, %v", c, err)
	}
	if err := s.OpenExpired(KindDownload, tok, &c, 30*time.Minute); !errors.Is(err, ErrExpired) {
		t.Errorf("past grace: %v", err)
	}
	// An expired ticket that was never genuine is invalid, not merely expired.
	if err := NewSigner("other").OpenExpired(KindDownload, tok, &c, 24*time.Hour); !errors.Is(err, ErrInvalid) {
		t.Errorf("foreign key within grace: %v", err)
	}
}

func TestReceiptsAreBoundToUploadHashAndEnd(t *testing.T) {
	s := NewSigner("secret")
	r := s.Receipt("version-1", "aabb", false)
	if !s.ReceiptValid("version-1", "aabb", false, r) {
		t.Fatal("a receipt must verify for what it was issued for")
	}
	for name, ok := range map[string]bool{
		"another upload": s.ReceiptValid("version-2", "aabb", false, r),
		"another hash":   s.ReceiptValid("version-1", "ccdd", false, r),
		"as final chunk": s.ReceiptValid("version-1", "aabb", true, r),
		"empty":          s.ReceiptValid("version-1", "aabb", false, ""),
	} {
		if ok {
			t.Errorf("a receipt must not verify for %s", name)
		}
	}
	if s.Receipt("v", "h", true) == s.Receipt("v", "h", false) {
		t.Error("the final-chunk receipt must differ")
	}
	// A receipt is not a ticket signature over the same bytes.
	if NewSigner("secret").Receipt("a", "b", false) != s.Receipt("a", "b", false) {
		t.Error("receipts must be deterministic for a key")
	}
}
