package service

import (
	"fmt"
	"testing"
	"time"

	"github.com/alireza0/x-ui/database/model"
)

func TestComputeInboundSpeeds(t *testing.T) {
	prev := map[string]inboundCounter{
		"inbound-a": {Up: 1000, Down: 4000},
		"inbound-b": {Up: 500, Down: 500},
	}
	cur := map[string]inboundCounter{
		"inbound-a": {Up: 1400, Down: 12000},
		"inbound-b": {Up: 500, Down: 1500},
		"inbound-c": {Up: 300, Down: 100},
	}
	got := computeInboundSpeeds(prev, cur, 2*time.Second)

	if got["inbound-a"].Up != 200 || got["inbound-a"].Down != 4000 {
		t.Fatalf("inbound-a = %+v, want up=200 down=4000", got["inbound-a"])
	}
	if got["inbound-b"].Up != 0 || got["inbound-b"].Down != 500 {
		t.Fatalf("inbound-b = %+v, want up=0 down=500", got["inbound-b"])
	}
	if got["inbound-c"].Up != 150 || got["inbound-c"].Down != 50 {
		t.Fatalf("inbound-c = %+v, want up=150 down=50", got["inbound-c"])
	}
}

func TestComputeInboundSpeedsCounterReset(t *testing.T) {
	prev := map[string]inboundCounter{
		"inbound-a": {Up: 9000, Down: 9000},
	}
	cur := map[string]inboundCounter{
		"inbound-a": {Up: 400, Down: 200},
	}
	got := computeInboundSpeeds(prev, cur, 2*time.Second)
	if got["inbound-a"].Up != 200 || got["inbound-a"].Down != 100 {
		t.Fatalf("after reset = %+v, want up=200 down=100", got["inbound-a"])
	}

	got = computeInboundSpeeds(prev, map[string]inboundCounter{"inbound-a": {}}, 2*time.Second)
	if got["inbound-a"].Up != 0 || got["inbound-a"].Down != 0 {
		t.Fatalf("zeroed counters = %+v, want zeros", got["inbound-a"])
	}
}

func TestComputeInboundSpeedsInvalidInterval(t *testing.T) {
	prev := map[string]inboundCounter{"inbound-a": {Up: 1, Down: 1}}
	cur := map[string]inboundCounter{"inbound-a": {Up: 100, Down: 100}}
	for _, dt := range []time.Duration{0, -time.Second} {
		if got := computeInboundSpeeds(prev, cur, dt); len(got) != 0 {
			t.Fatalf("dt=%v got %v, want empty", dt, got)
		}
	}
}

func TestTopInboundSpeeds(t *testing.T) {
	inbounds := []model.Inbound{
		{Tag: "inbound-1", Remark: "one", Port: 20001},
		{Tag: "inbound-2", Remark: "", Port: 20002},
		{Tag: "inbound-3", Remark: "three", Port: 20003},
		{Tag: "inbound-4", Remark: "idle", Port: 20004},
		{Tag: "", Remark: "no tag", Port: 20005},
	}
	inbounds = append(inbounds, model.Inbound{Tag: "inbound-6", Remark: "six", Port: 20006})
	for i := 7; i <= 12; i++ {
		inbounds = append(inbounds, model.Inbound{Tag: fmt.Sprintf("inbound-%d", i), Port: 20000 + i})
	}
	speeds := map[string]inboundCounter{
		"inbound-1":  {Up: 100, Down: 100},
		"inbound-2":  {Up: 0, Down: 50},
		"inbound-3":  {Up: 1000, Down: 2000},
		"inbound-4":  {},
		"inbound-6":  {Up: 100, Down: 100},
		"inbound-90": {Up: 9999, Down: 9999},
	}
	for i := 7; i <= 12; i++ {
		speeds[fmt.Sprintf("inbound-%d", i)] = inboundCounter{Up: int64(i), Down: int64(i)}
	}

	got := topInboundSpeeds(inbounds, speeds, 10)
	if len(got) != 10 {
		t.Fatalf("len = %d, want 10", len(got))
	}
	if got[0].Tag != "inbound-3" || got[0].Total != 3000 {
		t.Fatalf("first = %+v, want inbound-3 total 3000", got[0])
	}
	if got[1].Tag != "inbound-1" {
		t.Fatalf("second = %+v, want inbound-1 (port tie-break)", got[1])
	}
	if got[2].Tag != "inbound-6" {
		t.Fatalf("third = %+v, want inbound-6", got[2])
	}
	if got[3].Tag != "inbound-2" || got[3].Total != 50 {
		t.Fatalf("fourth = %+v, want inbound-2 total 50", got[3])
	}
	for _, item := range got {
		if item.Tag == "inbound-4" || item.Tag == "inbound-90" || item.Tag == "" {
			t.Fatalf("unexpected item %+v", item)
		}
	}
	if got[len(got)-1].Tag != "inbound-7" {
		t.Fatalf("last = %+v, want inbound-7 after top-10 cut", got[len(got)-1])
	}
}

func TestTopInboundSpeedsEmpty(t *testing.T) {
	got := topInboundSpeeds([]model.Inbound{{Tag: "inbound-1", Port: 1}}, map[string]inboundCounter{}, 10)
	if len(got) != 0 {
		t.Fatalf("got %v, want empty", got)
	}
}
