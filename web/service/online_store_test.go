package service

import (
	"testing"
	"time"

	"github.com/alireza0/x-ui/iplimit"
	"github.com/alireza0/x-ui/xray"
)

type recordingFirewall struct {
	supported  bool
	batchCalls [][]iplimit.BlockKey
}

func (f *recordingFirewall) Supported() bool { return f.supported }
func (f *recordingFirewall) Init() error     { return nil }
func (f *recordingFirewall) Stop() error     { return nil }

func (f *recordingFirewall) Block(key iplimit.BlockKey) error {
	return f.BlockMany([]iplimit.BlockKey{key})
}

func (f *recordingFirewall) BlockMany(keys []iplimit.BlockKey) error {
	f.batchCalls = append(f.batchCalls, append([]iplimit.BlockKey(nil), keys...))
	return nil
}

func resetIpLimitTestState(fw iplimit.Firewall) {
	ipLimitMu.Lock()
	ipLimitFw = fw
	ipBlockAfterRemove = false
	ipLimitClients = map[string]*IpLimitClientState{}
	blockedIPs = map[blockedKey]int64{}
	blockedApplied = map[blockedKey]struct{}{}
	lastBlockRefresh = time.Time{}
	ipLimitMu.Unlock()
}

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

func TestIpLimitBatchApplyAndThrottle(t *testing.T) {
	fw := &recordingFirewall{supported: true}
	resetIpLimitTestState(fw)
	t.Cleanup(func() { resetIpLimitTestState(nil) })

	ipLimitMu.Lock()
	ipLimitClients["u@x"] = &IpLimitClientState{IpLimit: 1, Port: 20000}
	ipLimitMu.Unlock()

	now := time.Now().Unix()
	users := []xray.OnlineUserInfo{{
		Email: "u@x",
		IPs:   map[string]int64{"1.1.1.1": now, "2.2.2.2": now + 1},
	}}
	updateIpLimitOnlineIPs(users)
	reapplyBlocks()
	if len(fw.batchCalls) != 1 || len(fw.batchCalls[0]) != 1 || fw.batchCalls[0][0].IP != "2.2.2.2" {
		t.Fatalf("first batch = %+v, want only 2.2.2.2", fw.batchCalls)
	}

	// No state change inside the refresh interval must not touch nftables.
	updateIpLimitOnlineIPs(users)
	reapplyBlocks()
	if len(fw.batchCalls) != 1 {
		t.Fatalf("throttled refresh called nftables again: %+v", fw.batchCalls)
	}

	// A newly over-limit IP is applied immediately on its own.
	users[0].IPs["3.3.3.3"] = now + 2
	updateIpLimitOnlineIPs(users)
	reapplyBlocks()
	if len(fw.batchCalls) != 2 || len(fw.batchCalls[1]) != 1 || fw.batchCalls[1][0].IP != "3.3.3.3" {
		t.Fatalf("new block batch = %+v, want only 3.3.3.3", fw.batchCalls)
	}

	// All active blocks are refreshed together once the interval elapses.
	ipLimitMu.Lock()
	lastBlockRefresh = time.Now().Add(-ipLimitBlockRefreshInterval - time.Second)
	ipLimitMu.Unlock()
	reapplyBlocks()
	if len(fw.batchCalls) != 3 || len(fw.batchCalls[2]) != 2 {
		t.Fatalf("periodic batch = %+v, want 2 keys", fw.batchCalls)
	}
	seen := map[string]bool{}
	for _, key := range fw.batchCalls[2] {
		seen[key.IP] = true
	}
	if !seen["2.2.2.2"] || !seen["3.3.3.3"] {
		t.Fatalf("periodic batch keys = %+v", fw.batchCalls[2])
	}
}

func TestReapplyBlocksDropsExpired(t *testing.T) {
	fw := &recordingFirewall{supported: true}
	resetIpLimitTestState(fw)
	t.Cleanup(func() { resetIpLimitTestState(nil) })

	key := blockedKey{IP: "4.4.4.4", Port: 443}
	ipLimitMu.Lock()
	blockedIPs[key] = time.Now().Add(-time.Second).Unix()
	blockedApplied[key] = struct{}{}
	lastBlockRefresh = time.Now()
	ipLimitMu.Unlock()

	reapplyBlocks()
	if len(fw.batchCalls) != 0 {
		t.Fatalf("expired key was applied: %+v", fw.batchCalls)
	}
	ipLimitMu.RLock()
	defer ipLimitMu.RUnlock()
	if len(blockedIPs) != 0 || len(blockedApplied) != 0 || !lastBlockRefresh.IsZero() {
		t.Fatalf("expired state not cleared: blocked=%v applied=%v refresh=%v", blockedIPs, blockedApplied, lastBlockRefresh)
	}
}

func TestHasIpLimitWork(t *testing.T) {
	fw := &recordingFirewall{supported: true}
	resetIpLimitTestState(fw)
	t.Cleanup(func() { resetIpLimitTestState(nil) })

	if HasIpLimitWork() {
		t.Fatal("empty ip limit state reported work")
	}
	ipLimitMu.Lock()
	ipLimitClients["u@x"] = &IpLimitClientState{IpLimit: 1, Port: 20000}
	ipLimitMu.Unlock()
	if !HasIpLimitWork() {
		t.Fatal("limit client did not report work")
	}
	resetIpLimitTestState(&recordingFirewall{supported: false})
	if HasIpLimitWork() {
		t.Fatal("unsupported firewall reported work")
	}
}
