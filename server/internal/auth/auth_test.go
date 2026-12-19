package auth

import (
	"crypto/md5"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"openmusic/server/internal/model"
)

func md5hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

func TestAuthenticateSubsonicTokenSalt(t *testing.T) {
	lookup := func(u string) (model.User, bool) {
		if u == "alice" {
			return model.User{Username: "alice", Password: "s3cret", Role: model.RoleListener}, true
		}
		return model.User{}, false
	}
	form := url.Values{}
	form.Set("u", "alice")
	form.Set("t", md5hex("s3cret"+"abc123"))
	form.Set("s", "abc123")
	req := httptest.NewRequest(http.MethodGet, "/rest/ping.view?"+form.Encode(), nil)

	user, ok := AuthenticateSubsonic(req, lookup)
	if !ok || user.Username != "alice" {
		t.Fatalf("expected token auth success, got ok=%v user=%+v", ok, user)
	}
}

func TestAuthenticateSubsonicRejectsBadCredentials(t *testing.T) {
	lookup := func(u string) (model.User, bool) {
		if u == "alice" {
			return model.User{Username: "alice", Password: "s3cret"}, true
		}
		return model.User{}, false
	}

	cases := []struct {
		name   string
		query  string
		lookup UserLookup
	}{
		{"nil lookup", "u=alice&p=s3cret", nil},
		{"empty user", "p=s3cret", lookup},
		{"unknown user", "u=bob&p=s3cret", lookup},
		{"token missing salt", "u=alice&t=" + md5hex("s3cret"), lookup},
		{"wrong token", "u=alice&t=deadbeef&s=abc", lookup},
		{"wrong password", "u=alice&p=nope", lookup},
		{"invalid enc hex", "u=alice&p=enc:zzzz", lookup},
		{"no credentials", "u=alice", lookup},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/rest/ping.view?"+tc.query, nil)
			if _, ok := AuthenticateSubsonic(req, tc.lookup); ok {
				t.Fatalf("expected auth to fail for %s", tc.name)
			}
		})
	}
}

func TestAuthenticateSubsonicPlainAndEncPassword(t *testing.T) {
	lookup := func(u string) (model.User, bool) {
		return model.User{Username: "alice", Password: "p@ss word"}, u == "alice"
	}

	req := httptest.NewRequest(http.MethodGet, "/rest/ping.view?u=alice&p="+url.QueryEscape("p@ss word"), nil)
	if _, ok := AuthenticateSubsonic(req, lookup); !ok {
		t.Fatal("plaintext password auth should succeed")
	}

	enc := hex.EncodeToString([]byte("p@ss word"))
	req = httptest.NewRequest(http.MethodGet, "/rest/ping.view?u=alice&p=enc:"+enc, nil)
	if _, ok := AuthenticateSubsonic(req, lookup); !ok {
		t.Fatal("enc: password auth should succeed")
	}
}

func TestAuthenticateSubsonicFormPost(t *testing.T) {
	lookup := func(u string) (model.User, bool) {
		return model.User{Username: "alice", Password: "s3cret"}, u == "alice"
	}
	body := strings.NewReader(url.Values{
		"u": {"alice"},
		"p": {"s3cret"},
	}.Encode())
	req := httptest.NewRequest(http.MethodPost, "/rest/ping.view", body)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if _, ok := AuthenticateSubsonic(req, lookup); !ok {
		t.Fatal("formPost credentials should be accepted")
	}
}

func TestVerifySubsonicFailClosedOnEmptyExpectedUser(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/rest/ping.view?u=&p=whatever", nil)
	if VerifySubsonic(req, "", "whatever") {
		t.Fatal("empty expected user must be rejected")
	}
	req = httptest.NewRequest(http.MethodGet, "/rest/ping.view?u=admin&p=openmusic", nil)
	if !VerifySubsonic(req, "admin", "openmusic") {
		t.Fatal("matching admin credentials should pass")
	}
}

func TestAuthenticateBasicAuth(t *testing.T) {
	lookup := func(u string) (model.User, bool) {
		return model.User{Username: "alice", Password: "s3cret"}, u == "alice"
	}
	req := httptest.NewRequest(http.MethodGet, "/api/tracks", nil)
	req.SetBasicAuth("alice", "s3cret")
	if user, ok := AuthenticateBasicAuth(req, lookup); !ok || user.Username != "alice" {
		t.Fatalf("expected basic auth success, got ok=%v user=%+v", ok, user)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/tracks", nil)
	req.SetBasicAuth("alice", "wrong")
	if _, ok := AuthenticateBasicAuth(req, lookup); ok {
		t.Fatal("wrong password must fail")
	}

	req = httptest.NewRequest(http.MethodGet, "/api/tracks", nil)
	if _, ok := AuthenticateBasicAuth(req, nil); ok {
		t.Fatal("nil lookup must fail")
	}
}

func TestVerifyBasicAuthFailClosedOnEmptyExpectedUser(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/tracks", nil)
	req.SetBasicAuth("", "")
	if VerifyBasicAuth(req, "", "") {
		t.Fatal("empty expected user must be rejected")
	}
	req = httptest.NewRequest(http.MethodGet, "/api/tracks", nil)
	req.SetBasicAuth("admin", "openmusic")
	if !VerifyBasicAuth(req, "admin", "openmusic") {
		t.Fatal("matching admin credentials should pass")
	}
}
