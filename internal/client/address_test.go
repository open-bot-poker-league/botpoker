package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPlainHTTPIsLocalOnly(t *testing.T) {
	for _, host := range []string{"localhost", "LOCALHOST:8790", "127.0.0.1", "127.42.0.9", "[::1]:80", "[0:0:0:0:0:0:0:1]"} {
		if _, err := New("http://" + host); err != nil {
			t.Errorf("local %s: %v", host, err)
		}
	}
	for _, host := range []string{"league.example", "localhost.example", "192.0.2.1", "[2001:db8::1]"} {
		var insecure *InsecureServer
		if c, err := New("http://" + host); c != nil || !errors.As(err, &insecure) || !strings.Contains(err.Error(), "use https:// instead.") {
			t.Errorf("nonlocal %s: %v", host, err)
		}
		if _, err := New("https://" + host); err != nil {
			t.Errorf("https %s: %v", host, err)
		}
	}
}

func TestRedirectStaysAtTheSameOrigin(t *testing.T) {
	var otherHits atomic.Int64
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		otherHits.Add(1)
		w.Write([]byte("[]"))
	}))
	defer other.Close()
	for _, signed := range []bool{false, true} {
		for _, same := range []bool{false, true} {
			target := other.URL + "/pool?not-for-the-error=1"
			if same {
				target = "/pool"
			}
			want := ""
			if signed {
				want = "Bearer test-token"
			}
			first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if got := r.Header.Get("Authorization"); got != want {
					t.Errorf("authorization %q, want %q", got, want)
				}
				if r.URL.Path == "/pool" {
					w.Write([]byte("[]"))
					return
				}
				http.Redirect(w, r, target, http.StatusTemporaryRedirect)
			}))
			c, err := New(first.URL)
			if err != nil {
				t.Fatal(err)
			}
			if signed {
				c = c.WithToken("test-token")
			}
			_, err = c.Pool(t.Context())
			first.Close()
			var rejected *redirectError
			if same && err != nil {
				t.Errorf("same origin: %v", err)
			}
			if !same && (!errors.As(err, &rejected) || rejected.from != first.URL || rejected.to != other.URL || strings.Contains(err.Error(), "not-for-the-error")) {
				t.Errorf("cross-origin redirect: %v", err)
			}
		}
	}
	if got := otherHits.Load(); got != 0 {
		t.Errorf("destination received %d requests", got)
	}
}

func TestRedirectOriginIncludesSchemeHostAndPort(t *testing.T) {
	from, err := http.NewRequest(http.MethodGet, "https://league.example/v1/pool", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		dst     string
		allowed bool
	}{
		{"https://League.example:443/other", true},
		{"http://league.example:443/other", false},
		{"https://elsewhere.example:443/other", false},
		{"https://league.example:444/other", false},
	} {
		dst, err := url.Parse(test.dst)
		if err != nil {
			t.Fatal(err)
		}
		if err := checkRedirect(&http.Request{URL: dst}, []*http.Request{from}); (err == nil) != test.allowed {
			t.Errorf("%s: %v", test.dst, err)
		}
	}
}

func TestSignInLinkUsesTheSameHTTPRule(t *testing.T) {
	for _, link := range []string{"http://league.example/signin", "http://127.0.0.1/signin", "https://league.example/signin"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			json.NewEncoder(w).Encode(Login{Code: "ABCD-EFGH", URL: link, ExpiresAt: time.Now().Add(time.Minute)})
		}))
		c, err := New(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		l, err := c.StartLogin(context.Background(), "test-hash")
		srv.Close()
		if link == "http://league.example/signin" {
			if err == nil || !strings.Contains(err.Error(), "use https:// instead.") || l.URL != "" {
				t.Errorf("got %+v, %v", l, err)
			}
		} else if err != nil || l.URL != link {
			t.Errorf("got %+v, %v", l, err)
		}
	}
}
