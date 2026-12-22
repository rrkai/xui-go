package xray

import (
	"testing"

	statsService "github.com/xtls/xray-core/app/stats/command"
)

func TestParseInboundTraffic(t *testing.T) {
	stats := []*statsService.Stat{
		{Name: "inbound>>>inbound-20001>>>traffic>>>uplink", Value: 120},
		{Name: "inbound>>>inbound-20001>>>traffic>>>downlink", Value: 340},
		{Name: "inbound>>>inbound-20002>>>traffic>>>uplink", Value: 5},
		{Name: "inbound>>>api>>>traffic>>>uplink", Value: 999},
		{Name: "inbound>>>inbound-20002>>>traffic>>>downlink", Value: 7},
		{Name: "outbound>>>direct>>>traffic>>>uplink", Value: 88},
		{Name: "user>>>a@b>>>traffic>>>uplink", Value: 44},
		{Name: "inbound>>>broken", Value: 1},
	}
	got := parseInboundTraffic(stats)
	if len(got) != 2 {
		t.Fatalf("len = %d, want 2: %+v", len(got), got)
	}
	a := got["inbound-20001"]
	if a == nil || !a.IsInbound || a.Tag != "inbound-20001" || a.Up != 120 || a.Down != 340 {
		t.Fatalf("inbound-20001 = %+v", a)
	}
	b := got["inbound-20002"]
	if b == nil || b.Up != 5 || b.Down != 7 {
		t.Fatalf("inbound-20002 = %+v", b)
	}
	if _, ok := got["api"]; ok {
		t.Fatalf("api inbound must be skipped")
	}
}
