package idcsmart

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestClientLogsInAndRetriesExpiredToken(t *testing.T) {
	var logins atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/zjmf_api_login":
			fmt.Fprintf(w, `{"status":200,"jwt":"token-%d"}`, logins.Add(1))
		case "/v1/funds":
			if r.Header.Get("Authorization") == "Bearer token-1" {
				w.WriteHeader(401)
				return
			}
			fmt.Fprint(w, `{"status":200,"data":{"credit":"12.50"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	c := New(ts.URL, "account", "secret", false)
	funds, err := c.GetFunds(context.Background())
	if err != nil || funds.Credit != "12.50" || logins.Load() != 2 {
		t.Fatalf("funds=%+v logins=%d err=%v", funds, logins.Load(), err)
	}
}
