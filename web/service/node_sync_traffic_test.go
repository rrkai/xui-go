package service

import (
	"encoding/json"
	"testing"

	"github.com/alireza0/x-ui/database/model"
	"github.com/alireza0/x-ui/xray"
)

func TestTrafficSyncConfigDefaultsAndValidation(t *testing.T) {
	initTrafficTestDB(t)
	svc := &NodeSyncService{}

	enabled, interval, err := svc.TrafficSyncConfig()
	if err != nil {
		t.Fatalf("read defaults: %v", err)
	}
	if !enabled || interval != 10 {
		t.Fatalf("defaults = enabled:%v interval:%d, want true/10", enabled, interval)
	}

	if err := svc.SetTrafficSyncConfig(false, 5); err != nil {
		t.Fatalf("save config: %v", err)
	}
	enabled, interval, err = svc.TrafficSyncConfig()
	if err != nil {
		t.Fatalf("read saved config: %v", err)
	}
	if enabled || interval != 5 {
		t.Fatalf("saved = enabled:%v interval:%d, want false/5", enabled, interval)
	}

	if err := svc.SetTrafficSyncConfig(true, 2); err == nil {
		t.Fatal("unsupported interval should be rejected")
	}
}

func TestTrafficSyncApplySnapshot(t *testing.T) {
	db := initTrafficTestDB(t)
	svc := &NodeSyncService{}
	localPanelId, err := (&SettingService{}).GetPanelUUID()
	if err != nil {
		t.Fatalf("get panel id: %v", err)
	}
	if err := db.Create(&model.SyncNode{PeerId: "panel-a", Passive: true, Ready: true}).Error; err != nil {
		t.Fatalf("create peer: %v", err)
	}
	settings, _ := json.Marshal(map[string]interface{}{
		"clients": []map[string]interface{}{
			{"email": "alice@test", "id": "alice-id", "enable": true},
			{"email": "bob@test", "id": "bob-id", "enable": true},
			{"email": "carol@test", "id": "carol-id", "enable": true},
		},
	})
	inbound := &model.Inbound{
		Tag:      "in-1",
		Protocol: model.VLESS,
		Settings: string(settings),
		Enable:   true,
		Up:       1,
		Down:     2,
	}
	if err := db.Create(inbound).Error; err != nil {
		t.Fatalf("create inbound: %v", err)
	}
	outbound := &model.Outbound{Tag: "out-1", Up: 3, Down: 4}
	if err := db.Create(outbound).Error; err != nil {
		t.Fatalf("create outbound: %v", err)
	}
	rows := []xray.ClientTraffic{
		{InboundId: inbound.Id, Email: "alice@test", Enable: true, Up: 1, Down: 2, Total: 1000},
		{InboundId: inbound.Id, Email: "bob@test", Enable: true, Up: 3, Down: 4, Total: 1000},
		{InboundId: inbound.Id, Email: "carol@test", Enable: true, Up: 5, Down: 6, Total: 100},
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatalf("create client traffic: %v", err)
	}

	payload := &SyncTrafficPayload{
		PanelId: "panel-a",
		Clients: []SyncTrafficClient{
			{Email: "alice@test", Up: 100, Down: 200, Enable: true},
			{Email: "bob@test", Up: 10, Down: 20, Enable: false},
			{Email: "carol@test", Up: 60, Down: 50, Enable: true},
			{Email: "unknown@test", Up: 1, Down: 1, Enable: true},
		},
		Inbounds:  []SyncTrafficTag{{Tag: "in-1", Up: 111, Down: 222}, {Tag: "missing", Up: 9, Down: 9}},
		Outbounds: []SyncTrafficTag{{Tag: "out-1", Up: 333, Down: 444}, {Tag: "missing", Up: 9, Down: 9}},
	}
	result, err := svc.ReceiveTraffic(payload)
	if err != nil {
		t.Fatalf("receive traffic: %v", err)
	}
	if result.Clients != 3 || result.ClientsSkipped != 1 || result.Inbounds != 1 || result.Outbounds != 1 {
		t.Fatalf("unexpected apply counts: %+v", result)
	}

	checkClient := func(email string, wantUp, wantDown int64, wantEnable bool) {
		t.Helper()
		var row xray.ClientTraffic
		if err := db.Where("email = ?", email).First(&row).Error; err != nil {
			t.Fatalf("load %s: %v", email, err)
		}
		if row.Up != wantUp || row.Down != wantDown || row.Enable != wantEnable {
			t.Fatalf("%s = up:%d down:%d enable:%v, want %d/%d/%v", email, row.Up, row.Down, row.Enable, wantUp, wantDown, wantEnable)
		}
	}
	checkClient("alice@test", 100, 200, true)
	checkClient("bob@test", 10, 20, false)
	// carol is over quota in the received snapshot, so the sync must keep her blocked.
	checkClient("carol@test", 60, 50, false)

	var gotInbound model.Inbound
	if err := db.First(&gotInbound, inbound.Id).Error; err != nil {
		t.Fatalf("load inbound: %v", err)
	}
	if gotInbound.Up != 111 || gotInbound.Down != 222 {
		t.Fatalf("inbound counters = %d/%d, want 111/222", gotInbound.Up, gotInbound.Down)
	}
	var gotOutbound model.Outbound
	if err := db.First(&gotOutbound, outbound.Id).Error; err != nil {
		t.Fatalf("load outbound: %v", err)
	}
	if gotOutbound.Up != 333 || gotOutbound.Down != 444 {
		t.Fatalf("outbound counters = %d/%d, want 333/444", gotOutbound.Up, gotOutbound.Down)
	}

	built, err := svc.buildTrafficPayload()
	if err != nil {
		t.Fatalf("build payload: %v", err)
	}
	if built.PanelId != localPanelId || len(built.Clients) != 3 {
		t.Fatalf("unexpected built payload: panel=%s clients=%d", built.PanelId, len(built.Clients))
	}
	foundInbound := false
	for _, item := range built.Inbounds {
		if item.Tag == "in-1" && item.Up == 111 && item.Down == 222 {
			foundInbound = true
			break
		}
	}
	if !foundInbound {
		t.Fatalf("built payload missing inbound counters: %+v", built.Inbounds)
	}
	foundOutbound := false
	for _, item := range built.Outbounds {
		if item.Tag == "out-1" && item.Up == 333 && item.Down == 444 {
			foundOutbound = true
			break
		}
	}
	if !foundOutbound {
		t.Fatalf("built payload missing outbound counters: %+v", built.Outbounds)
	}
}

func TestTrafficSyncRejectsUnknownPeer(t *testing.T) {
	initTrafficTestDB(t)
	svc := &NodeSyncService{}
	if _, err := svc.ReceiveTraffic(&SyncTrafficPayload{PanelId: "panel-unknown"}); err == nil {
		t.Fatal("unknown peer should be rejected")
	}
}
