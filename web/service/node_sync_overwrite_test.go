package service

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/alireza0/x-ui/database/model"
	"github.com/alireza0/x-ui/xray"
)

func TestReceiveOverwriteReplacesPeerData(t *testing.T) {
	db := initTrafficTestDB(t)
	svc := &NodeSyncService{}
	localPanelId, err := (&SettingService{}).GetPanelUUID()
	if err != nil {
		t.Fatalf("get panel id: %v", err)
	}

	oldSettings, err := json.Marshal(map[string]interface{}{
		"clients": []map[string]interface{}{
			{"id": "11111111-1111-1111-1111-111111111111", "email": "shared@test", "enable": true},
			{"id": "22222222-2222-2222-2222-222222222222", "email": "stale@test", "enable": true},
		},
	})
	if err != nil {
		t.Fatalf("marshal old settings: %v", err)
	}
	oldInbound := &model.Inbound{
		Tag:            "stale-in",
		Port:           2100,
		Protocol:       model.VLESS,
		Settings:       string(oldSettings),
		StreamSettings: "{}",
		Enable:         true,
		Up:             5,
		Down:           6,
	}
	if err := db.Create(oldInbound).Error; err != nil {
		t.Fatalf("create old inbound: %v", err)
	}
	if err := db.Create(&model.Outbound{Tag: "stale-out", Protocol: "freedom", Settings: "{}", Sort: 9}).Error; err != nil {
		t.Fatalf("create old outbound: %v", err)
	}
	if err := db.Create(&model.RoutingRule{Tag: "stale-rule", RawJson: `{"type":"field","domain":["old.example"]}`}).Error; err != nil {
		t.Fatalf("create old rule: %v", err)
	}
	trafficRows := []xray.ClientTraffic{
		{InboundId: oldInbound.Id, Email: "shared@test", Enable: true, Up: 10, Down: 20, Total: 1000},
		{InboundId: oldInbound.Id, Email: "stale@test", Enable: true, Up: 30, Down: 40, Total: 1000},
	}
	if err := db.Create(&trafficRows).Error; err != nil {
		t.Fatalf("create old traffic: %v", err)
	}
	oldStates := []model.SyncItemState{
		{Kind: SyncKindInbound, Key: "stale-in", ChangedAt: 9999},
		{Kind: SyncKindInbound, Key: "ghost", ChangedAt: 8888, Deleted: true},
		{Kind: SyncKindInbound, Key: "keep-in", ChangedAt: 1},
	}
	if err := db.Create(&oldStates).Error; err != nil {
		t.Fatalf("create old state: %v", err)
	}

	newSettings, err := json.Marshal(map[string]interface{}{
		"clients": []map[string]interface{}{
			{"id": "33333333-3333-3333-3333-333333333333", "email": "shared@test", "enable": true},
			{"id": "44444444-4444-4444-4444-444444444444", "email": "new@test", "enable": true},
		},
	})
	if err != nil {
		t.Fatalf("marshal target settings: %v", err)
	}
	targetInbound := &model.Inbound{
		Tag:            "keep-in",
		Port:           2001,
		Protocol:       model.VLESS,
		Settings:       string(newSettings),
		StreamSettings: "{}",
		Remark:         "from A",
		Enable:         true,
	}
	targetOutbound := &model.Outbound{Tag: "a-out", Protocol: "freedom", Settings: `{"domainStrategy":"UseIP"}`, Sort: 0}
	targetRule := &model.RoutingRule{Tag: "keep-rule", RawJson: `{"type":"field","outboundTag":"a-out","domain":["example.com"]}`}
	targetState := map[string]SyncItemState{
		SyncStateKey(SyncKindInbound, "keep-in"): {ChangedAt: 12345},
		SyncStateKey(SyncKindOutbound, "a-out"):  {ChangedAt: 12346},
		SyncStateKey(SyncKindRule, "keep-rule"):  {ChangedAt: 12347},
	}
	meta := panelTimeNow()
	payload := &SyncPayload{
		App:          SyncAppID,
		Version:      "26.30",
		PanelId:      "panel-a",
		Title:        "Panel A",
		Timezone:     meta.Setting,
		ZoneName:     meta.Zone,
		UtcOffset:    meta.Offset,
		ServerTime:   meta.Now,
		Inbounds:     []*model.Inbound{targetInbound},
		Outbounds:    []*model.Outbound{targetOutbound},
		RoutingRules: []*model.RoutingRule{targetRule},
		State:        targetState,
	}

	result, err := svc.ReceiveOverwrite(payload)
	if err != nil {
		t.Fatalf("receive overwrite: %v", err)
	}
	if result.InboundChanges.Added != 1 || result.InboundChanges.Deleted != 1 || result.Inbounds != 2 {
		t.Fatalf("unexpected inbound changes: %+v", result)
	}
	if result.OutboundChanges.Added != 1 || result.OutboundChanges.Deleted != 3 {
		t.Fatalf("unexpected outbound changes: %+v", result.OutboundChanges)
	}
	if result.RuleChanges.Added != 1 || result.RuleChanges.Deleted != 1 {
		t.Fatalf("unexpected rule changes: %+v", result.RuleChanges)
	}

	var inbounds []*model.Inbound
	if err := db.Find(&inbounds).Error; err != nil {
		t.Fatalf("load inbounds: %v", err)
	}
	if len(inbounds) != 1 || inbounds[0].Tag != "keep-in" || inbounds[0].Remark != "from A" || inbounds[0].Port != 2001 {
		t.Fatalf("unexpected inbounds after overwrite: %+v", inbounds)
	}
	var outbounds []*model.Outbound
	if err := db.Find(&outbounds).Error; err != nil {
		t.Fatalf("load outbounds: %v", err)
	}
	if len(outbounds) != 1 || outbounds[0].Tag != "a-out" {
		t.Fatalf("unexpected outbounds after overwrite: %+v", outbounds)
	}
	var rules []*model.RoutingRule
	if err := db.Find(&rules).Error; err != nil {
		t.Fatalf("load rules: %v", err)
	}
	if len(rules) != 1 || rules[0].Tag != "keep-rule" {
		t.Fatalf("unexpected rules after overwrite: %+v", rules)
	}

	var shared xray.ClientTraffic
	if err := db.Where("email = ?", "shared@test").First(&shared).Error; err != nil {
		t.Fatalf("load shared traffic: %v", err)
	}
	if shared.Up != 10 || shared.Down != 20 {
		t.Fatalf("shared traffic = %d/%d, want preserved 10/20", shared.Up, shared.Down)
	}
	var staleCount int64
	db.Model(&xray.ClientTraffic{}).Where("email = ?", "stale@test").Count(&staleCount)
	if staleCount != 0 {
		t.Fatalf("stale traffic rows should be removed, got %d", staleCount)
	}

	var states []model.SyncItemState
	if err := db.Find(&states).Error; err != nil {
		t.Fatalf("load states: %v", err)
	}
	if len(states) != 3 {
		t.Fatalf("expected 3 synced states, got %+v", states)
	}
	foundKeep := false
	for _, state := range states {
		if state.Kind == SyncKindInbound && state.Key == "keep-in" {
			if state.ChangedAt != 12345 {
				t.Fatalf("keep-in state timestamp = %d, want 12345", state.ChangedAt)
			}
			foundKeep = true
		}
		if state.Key == "stale-in" || state.Key == "ghost" {
			t.Fatalf("stale state was not cleared: %+v", state)
		}
	}
	if !foundKeep {
		t.Fatalf("target state missing keep-in: %+v", states)
	}

	node := &model.SyncNode{}
	if err := db.Where("peer_id = ?", "panel-a").First(node).Error; err != nil {
		t.Fatalf("load passive peer: %v", err)
	}
	if !node.Passive || !node.Ready || node.LastSync <= 0 || node.Overwrite {
		t.Fatalf("unexpected passive peer state: %+v", node)
	}
	if !datasetContentEqual(parseSyncDataSet(node.BaseData), payload.dataset()) {
		t.Fatalf("peer base data was not reset to the pushed dataset")
	}

	localAfter, err := svc.BuildLocalDataSet()
	if err != nil {
		t.Fatalf("build local dataset: %v", err)
	}
	if !datasetContentEqual(localAfter, payload.dataset()) {
		t.Fatalf("local data does not match pushed dataset")
	}
	for key, want := range targetState {
		if got := localAfter.State[key]; got != want {
			t.Fatalf("state %s = %+v, want %+v", key, got, want)
		}
	}
	merged := mergeSyncData(parseSyncDataSet(node.BaseData), localAfter, payload.dataset(), localPanelId, "panel-a")
	if merged.Summary.Inbounds != (SyncKindCount{}) || merged.Summary.Outbounds != (SyncKindCount{}) || merged.Summary.RoutingRules != (SyncKindCount{}) {
		t.Fatalf("next merge should be clean, got %+v", merged.Summary)
	}
	if !datasetContentEqual(localAfter, merged.Data) {
		t.Fatalf("next merge should not resurrect stale data")
	}
}

func TestSyncPeerOverwriteInitialization(t *testing.T) {
	db := initTrafficTestDB(t)
	svc := &NodeSyncService{}
	localPanelId, err := (&SettingService{}).GetPanelUUID()
	if err != nil {
		t.Fatalf("get panel id: %v", err)
	}
	localInbound := &model.Inbound{
		Tag:            "local-in",
		Port:           2001,
		Protocol:       model.VLESS,
		Settings:       `{"clients":[]}`,
		StreamSettings: "{}",
		Enable:         true,
	}
	if err := db.Create(localInbound).Error; err != nil {
		t.Fatalf("create local inbound: %v", err)
	}

	var mu sync.Mutex
	var paths []string
	var received []*SyncPayload
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.Method+" "+r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		writeObj := func(obj interface{}) {
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "msg": "", "obj": obj})
		}
		switch r.URL.Path {
		case "/login":
			writeObj(nil)
		case "/xui/node_sync/info":
			meta := panelTimeNow()
			writeObj(&SyncPanelInfo{
				App:        SyncAppID,
				Version:    "26.30",
				PanelId:    "panel-b",
				Title:      "Node B",
				Timezone:   meta.Setting,
				ZoneName:   meta.Zone,
				ServerTime: meta.Now,
				UtcOffset:  meta.Offset,
			})
		case "/xui/node_sync/receive-overwrite":
			var payload SyncPayload
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				http.Error(w, "bad payload", http.StatusBadRequest)
				return
			}
			mu.Lock()
			received = append(received, &payload)
			mu.Unlock()
			writeObj(map[string]interface{}{
				"inbounds":        1,
				"inboundChanges":  map[string]int{"added": 1},
				"outboundChanges": map[string]int{},
				"ruleChanges":     map[string]int{},
				"hotReload":       true,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	encrypted, err := encryptSyncPassword("secret")
	if err != nil {
		t.Fatalf("encrypt password: %v", err)
	}
	node := &model.SyncNode{
		Remark:    "B",
		PeerTitle: "Node B",
		Address:   server.URL,
		Username:  "admin",
		Password:  encrypted,
		PeerId:    "panel-b",
		Sort:      1,
		Ready:     true,
		Overwrite: true,
		CreatedAt: time.Now().Unix(),
	}
	if err := db.Create(node).Error; err != nil {
		t.Fatalf("create sync node: %v", err)
	}

	batch, err := svc.SyncNodes(node.Id)
	if err != nil {
		t.Fatalf("sync node: %v", err)
	}
	if batch.Succeeded != 1 || len(batch.Items) != 1 {
		t.Fatalf("unexpected batch result: %+v", batch)
	}
	item := batch.Items[0]
	if !item.Success || !item.Overwrite || !item.Changed || !item.PeerChanged || item.PeerInbounds.Added != 1 || !item.HotReload || !item.PeerHotReload {
		t.Fatalf("unexpected overwrite sync item: %+v", item)
	}
	mu.Lock()
	pathCopy := append([]string(nil), paths...)
	mu.Unlock()
	for _, path := range pathCopy {
		if path == "GET /xui/node_sync/export" {
			t.Fatalf("overwrite sync must not pull the old peer dataset: %v", pathCopy)
		}
	}
	mu.Lock()
	if len(received) != 1 {
		mu.Unlock()
		t.Fatalf("expected 1 overwrite push, got %d", len(received))
	}
	firstPayload := received[0]
	mu.Unlock()
	if firstPayload.PanelId != localPanelId {
		t.Fatalf("payload panel id = %q, want %q", firstPayload.PanelId, localPanelId)
	}
	if len(firstPayload.Inbounds) != 1 || firstPayload.Inbounds[0].Tag != "local-in" {
		t.Fatalf("unexpected pushed inbounds: %+v", firstPayload.Inbounds)
	}
	if _, ok := firstPayload.State[SyncStateKey(SyncKindInbound, "local-in")]; !ok {
		t.Fatalf("pushed payload missing local inbound state: %+v", firstPayload.State)
	}

	var saved model.SyncNode
	if err := db.First(&saved, node.Id).Error; err != nil {
		t.Fatalf("reload node: %v", err)
	}
	if saved.Overwrite || saved.LastSync <= 0 {
		t.Fatalf("overwrite flag should clear after success: %+v", saved)
	}
	localData, err := svc.BuildLocalDataSet()
	if err != nil {
		t.Fatalf("build local dataset: %v", err)
	}
	if !datasetContentEqual(parseSyncDataSet(saved.BaseData), localData) {
		t.Fatalf("local base data was not reset to the pushed dataset")
	}

	manual, err := svc.OverwriteNode(node.Id)
	if err != nil {
		t.Fatalf("manual overwrite: %v", err)
	}
	if !manual.Overwrite || manual.PeerInbounds.Added != 1 {
		t.Fatalf("unexpected manual overwrite result: %+v", manual)
	}
	mu.Lock()
	receivedCount := len(received)
	mu.Unlock()
	if receivedCount != 2 {
		t.Fatalf("expected 2 overwrite pushes after manual overwrite, got %d", receivedCount)
	}
}

func TestUpdateNodeOverwriteFlag(t *testing.T) {
	db := initTrafficTestDB(t)
	svc := &NodeSyncService{}
	node := &model.SyncNode{
		Remark:    "B",
		Address:   "https://b.example",
		Username:  "admin",
		PeerId:    "panel-b",
		Sort:      1,
		Ready:     true,
		Overwrite: true,
		CreatedAt: time.Now().Unix(),
	}
	if err := db.Create(node).Error; err != nil {
		t.Fatalf("create node: %v", err)
	}
	views, err := svc.ListNodes()
	if err != nil {
		t.Fatalf("list nodes: %v", err)
	}
	if len(views) != 1 || !views[0].Overwrite {
		t.Fatalf("list nodes should expose overwrite flag: %+v", views)
	}
	disabled := false
	if _, err := svc.UpdateNode(node.Id, "B", "https://b.example", "admin", "", &disabled); err != nil {
		t.Fatalf("update node: %v", err)
	}
	views, err = svc.ListNodes()
	if err != nil {
		t.Fatalf("list nodes: %v", err)
	}
	if views[0].Overwrite {
		t.Fatalf("overwrite flag should be cleared")
	}
	if _, err := svc.UpdateNode(node.Id, "B", "https://b.example", "admin", "", nil); err != nil {
		t.Fatalf("update node without overwrite: %v", err)
	}
	views, err = svc.ListNodes()
	if err != nil {
		t.Fatalf("list nodes: %v", err)
	}
	if views[0].Overwrite {
		t.Fatalf("nil overwrite should preserve the current flag")
	}
}

func TestReceiveOverwriteRejectsSelf(t *testing.T) {
	initTrafficTestDB(t)
	svc := &NodeSyncService{}
	localPanelId, err := (&SettingService{}).GetPanelUUID()
	if err != nil {
		t.Fatalf("get panel id: %v", err)
	}
	if _, err := svc.ReceiveOverwrite(&SyncPayload{PanelId: localPanelId}); err == nil {
		t.Fatal("self overwrite should be rejected")
	}
}
