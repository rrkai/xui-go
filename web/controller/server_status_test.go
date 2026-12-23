package controller

import (
	"testing"
	"time"
)

func TestStatusActiveWindow(t *testing.T) {
	a := &ServerController{}
	a.markStatusRequested()
	if !a.statusActive() {
		t.Fatal("fresh status request should be active")
	}

	a.statusMu.Lock()
	a.lastGetStatusTime = time.Now().Add(-statusRefreshWindow - time.Second)
	a.statusMu.Unlock()
	if a.statusActive() {
		t.Fatal("status older than the refresh window should be inactive")
	}

	a.statusMu.Lock()
	a.lastGetStatusTime = time.Now().Add(-statusRefreshWindow + 5*time.Second)
	a.statusMu.Unlock()
	if !a.statusActive() {
		t.Fatal("status inside the refresh window should be active")
	}
}
