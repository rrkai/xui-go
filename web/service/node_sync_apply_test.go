package service

import (
	"testing"

	"github.com/alireza0/x-ui/database/model"
	"github.com/alireza0/x-ui/xray"
)

func TestApplyDataSetPreservesRowIDs(t *testing.T) {
	db := initTrafficTestDB(t)
	svc := &NodeSyncService{}
	userId := firstUserId()

	inboundA := &model.Inbound{
		Tag:            "in-a",
		Port:           1001,
		Protocol:       model.VLESS,
		Settings:       `{"clients":[{"id":"11111111-1111-1111-1111-111111111111","email":"user@test","enable":true}]}`,
		StreamSettings: "{}",
		Enable:         true,
	}
	inboundB := &model.Inbound{
		Tag:            "in-b",
		Port:           1002,
		Protocol:       model.VLESS,
		Settings:       `{"clients":[]}`,
		StreamSettings: "{}",
		Enable:         true,
	}
	outboundA := &model.Outbound{Tag: "out-a", Protocol: "freedom", Settings: "{}", Sort: 0}
	outboundB := &model.Outbound{Tag: "out-b", Protocol: "freedom", Settings: "{}", Sort: 1}
	if err := db.Create(inboundA).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(inboundB).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(outboundA).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(outboundB).Error; err != nil {
		t.Fatal(err)
	}
	traffic := &xray.ClientTraffic{InboundId: inboundA.Id, Email: "user@test", Enable: true, Up: 10, Down: 20}
	if err := db.Create(traffic).Error; err != nil {
		t.Fatal(err)
	}

	initialInboundIDs := map[string]int{"in-a": inboundA.Id, "in-b": inboundB.Id}
	initialOutboundIDs := map[string]int{"out-a": outboundA.Id, "out-b": outboundB.Id}
	initialTrafficID := traffic.Id
	dataset := &SyncDataSet{
		Inbounds:  []*model.Inbound{inboundA, inboundB},
		Outbounds: []*model.Outbound{outboundA, outboundB},
	}

	check := func(wantInbounds, wantOutbounds map[string]int) {
		t.Helper()
		var inbounds []model.Inbound
		if err := db.Find(&inbounds).Error; err != nil {
			t.Fatal(err)
		}
		if len(inbounds) != len(wantInbounds) {
			t.Fatalf("inbound count = %d, want %d", len(inbounds), len(wantInbounds))
		}
		for _, inbound := range inbounds {
			if want, ok := wantInbounds[inbound.Tag]; ok && inbound.Id != want {
				t.Fatalf("inbound %s id = %d, want %d", inbound.Tag, inbound.Id, want)
			}
		}
		var outbounds []model.Outbound
		if err := db.Find(&outbounds).Error; err != nil {
			t.Fatal(err)
		}
		if len(outbounds) != len(wantOutbounds) {
			t.Fatalf("outbound count = %d, want %d", len(outbounds), len(wantOutbounds))
		}
		for _, outbound := range outbounds {
			if want, ok := wantOutbounds[outbound.Tag]; ok && outbound.Id != want {
				t.Fatalf("outbound %s id = %d, want %d", outbound.Tag, outbound.Id, want)
			}
		}
		var gotTraffic xray.ClientTraffic
		if err := db.Where("email = ?", "user@test").First(&gotTraffic).Error; err != nil {
			t.Fatal(err)
		}
		if gotTraffic.Id != initialTrafficID || gotTraffic.Up != 10 || gotTraffic.Down != 20 {
			t.Fatalf("traffic row = id %d up/down %d/%d, want id %d 10/20", gotTraffic.Id, gotTraffic.Up, gotTraffic.Down, initialTrafficID)
		}
	}

	for i := 0; i < 5; i++ {
		if _, err := svc.applyDataSet(dataset, userId); err != nil {
			t.Fatalf("apply %d: %v", i, err)
		}
		check(initialInboundIDs, initialOutboundIDs)
	}

	inboundC := &model.Inbound{
		Tag:            "in-c",
		Port:           1003,
		Protocol:       model.VLESS,
		Settings:       `{"clients":[]}`,
		StreamSettings: "{}",
		Enable:         true,
	}
	outboundC := &model.Outbound{Tag: "out-c", Protocol: "freedom", Settings: "{}", Sort: 2}
	dataset.Inbounds = append(dataset.Inbounds, inboundC)
	dataset.Outbounds = append(dataset.Outbounds, outboundC)
	if _, err := svc.applyDataSet(dataset, userId); err != nil {
		t.Fatalf("apply with new rows: %v", err)
	}
	var savedC model.Inbound
	if err := db.Where("tag = ?", "in-c").First(&savedC).Error; err != nil {
		t.Fatal(err)
	}
	if savedC.Id != inboundB.Id+1 {
		t.Fatalf("new inbound id = %d, want %d (sequence must not keep growing)", savedC.Id, inboundB.Id+1)
	}
	var savedOutC model.Outbound
	if err := db.Where("tag = ?", "out-c").First(&savedOutC).Error; err != nil {
		t.Fatal(err)
	}
	if savedOutC.Id != outboundB.Id+1 {
		t.Fatalf("new outbound id = %d, want %d (sequence must not keep growing)", savedOutC.Id, outboundB.Id+1)
	}
	expectedInboundIDs := map[string]int{"in-a": inboundA.Id, "in-b": inboundB.Id, "in-c": savedC.Id}
	expectedOutboundIDs := map[string]int{"out-a": outboundA.Id, "out-b": outboundB.Id, "out-c": savedOutC.Id}
	for i := 0; i < 5; i++ {
		if _, err := svc.applyDataSet(dataset, userId); err != nil {
			t.Fatalf("apply new dataset %d: %v", i, err)
		}
		check(expectedInboundIDs, expectedOutboundIDs)
	}
}
