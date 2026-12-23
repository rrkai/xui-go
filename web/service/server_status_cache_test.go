package service

import (
	"testing"
	"time"
)

func TestStatusSlowCacheRefreshAndInvalidate(t *testing.T) {
	var cache statusSlowCache
	calls := 0
	load := func() statusSlowData {
		calls++
		return statusSlowData{
			diskCurrent: uint64(calls),
			tcpCount:    calls,
			udpCount:    calls + 10,
			hostName:    "host",
			ipv4:        "1.2.3.4",
		}
	}

	t0 := time.Unix(1700000000, 0)
	first := cache.get(t0, load)
	if calls != 1 || first.tcpCount != 1 || first.udpCount != 11 || first.hostName != "host" {
		t.Fatalf("first load: calls=%d data=%+v", calls, first)
	}

	cached := cache.get(t0.Add(9*time.Second), load)
	if calls != 1 || cached.tcpCount != 1 {
		t.Fatalf("cache not reused within 10s: calls=%d data=%+v", calls, cached)
	}

	refreshed := cache.get(t0.Add(10*time.Second), load)
	if calls != 2 || refreshed.tcpCount != 2 || refreshed.udpCount != 12 {
		t.Fatalf("cache did not refresh at 10s: calls=%d data=%+v", calls, refreshed)
	}

	cache.invalidate()
	forced := cache.get(t0.Add(10*time.Second), load)
	if calls != 3 || forced.tcpCount != 3 {
		t.Fatalf("invalidate did not force refresh: calls=%d data=%+v", calls, forced)
	}
}

func TestStatusSlowCacheCopiesTemps(t *testing.T) {
	var cache statusSlowCache
	calls := 0
	load := func() statusSlowData {
		calls++
		return statusSlowData{temps: []TempSensor{{Name: "cpu", Temp: 42}}}
	}

	t0 := time.Unix(1700000000, 0)
	got := cache.get(t0, load)
	got.temps[0].Temp = 99

	cached := cache.get(t0.Add(time.Second), load)
	if calls != 1 {
		t.Fatalf("cache not reused: calls=%d", calls)
	}
	if len(cached.temps) != 1 || cached.temps[0].Temp != 42 {
		t.Fatalf("cached temps mutated: %+v", cached.temps)
	}
}
