package service

import (
	"testing"
	"time"

	"github.com/alireza0/x-ui/xray"
)

func TestFilterActiveOnlineUsers(t *testing.T) {
	onlineActivityMu.Lock()
	onlineLastActive = map[string]time.Time{}
	onlineActivityMu.Unlock()

	now := time.Now()
	users := []xray.OnlineUserInfo{
		{Email: "active@x", Active: true},
		{Email: "idle@x"},
	}
	got := filterActiveOnlineUsers(users, now)
	if len(got) != 1 || got[0].Email != "active@x" {
		t.Fatalf("got %v, want only active@x", got)
	}

	// right after a traffic reset the counter is zero, but the user stays
	// online inside the window
	got = filterActiveOnlineUsers([]xray.OnlineUserInfo{{Email: "active@x"}}, now.Add(10*time.Second))
	if len(got) != 1 {
		t.Fatalf("dropped a client inside the window: %v", got)
	}

	got = filterActiveOnlineUsers([]xray.OnlineUserInfo{{Email: "active@x"}}, now.Add(onlineActivityWindow+time.Second))
	if len(got) != 0 {
		t.Fatalf("kept a client past the window: %v", got)
	}

	// seen again after dropping out
	got = filterActiveOnlineUsers([]xray.OnlineUserInfo{{Email: "active@x", Active: true}}, now.Add(time.Hour))
	if len(got) != 1 {
		t.Fatalf("did not bring an active client back: %v", got)
	}
}
