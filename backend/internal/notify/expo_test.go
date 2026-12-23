package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func expoServer(t *testing.T, status int, response string) (*ExpoClient, *http.Request, *[]byte) {
	t.Helper()
	got, body := &http.Request{}, &[]byte{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*got = *r
		*body, _ = io.ReadAll(r.Body)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, response)
	}))
	t.Cleanup(srv.Close)
	c := NewExpoClient("secret")
	c.baseURL = srv.URL
	return c, got, body
}

func TestSend(t *testing.T) {
	c, req, body := expoServer(t, 200, `{"data":[{"status":"ok","id":"t1"},{"status":"error","message":"gone","details":{"error":"DeviceNotRegistered"}}]}`)
	tickets, err := c.Send(context.Background(), []Message{{To: "a", ChannelID: "cinova", Data: MessageData{Screen: "movie", TMDBID: 5}}, {To: "b"}})
	if err != nil {
		t.Fatal(err)
	}
	if tickets[0].ID != "t1" || tickets[1].Details.Error != errDeviceNotRegistered {
		t.Fatalf("tickets = %+v", tickets)
	}
	if req.URL.Path != "/send" || req.Header.Get("Authorization") != "Bearer secret" {
		t.Fatalf("path %q, authorization %q", req.URL.Path, req.Header.Get("Authorization"))
	}
	var sent []map[string]interface{}
	if err := json.Unmarshal(*body, &sent); err != nil {
		t.Fatal(err)
	}
	data, _ := sent[0]["data"].(map[string]interface{})
	if sent[0]["to"] != "a" || sent[0]["channelId"] != "cinova" || data["screen"] != "movie" || data["tmdbId"] != 5.0 {
		t.Fatalf("body = %s", *body)
	}
}

func TestSendErrors(t *testing.T) {
	for want, tc := range map[string]struct {
		status   int
		response string
	}{
		"UNAUTHORIZED":             {401, `{"errors":[{"code":"UNAUTHORIZED","message":"no"}]}`},
		"status 502":               {502, `<html>`},
		"decode":                   {200, `<html>`},
		"0 tickets for 1 messages": {200, `{"data":[]}`},
	} {
		c, _, _ := expoServer(t, tc.status, tc.response)
		if _, err := c.Send(context.Background(), []Message{{To: "a"}}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q, got %v", want, err)
		}
	}
}

func TestReceipts(t *testing.T) {
	c, req, body := expoServer(t, 200, `{"data":{"t1":{"status":"error","details":{"error":"InvalidCredentials"}}}}`)
	got, err := c.Receipts(context.Background(), []string{"t1", "t2"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got["t1"].Details.Error != "InvalidCredentials" {
		t.Fatalf("receipts = %+v", got)
	}
	if req.URL.Path != "/getReceipts" || string(*body) != `{"ids":["t1","t2"]}` {
		t.Fatalf("%s %s", req.URL.Path, *body)
	}
}
