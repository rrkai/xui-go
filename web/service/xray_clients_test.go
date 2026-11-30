package service

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/alireza0/x-ui/database/model"
	"github.com/alireza0/x-ui/xray"
)

func TestPrepareInboundClientsDropsBlockedClients(t *testing.T) {
	inbound := &model.Inbound{
		Settings: `{"clients":[{"id":"a","email":"keep@example.com","enable":true,"totalGB":1},{"id":"b","email":"off@example.com","enable":false},{"id":"c","email":"quota@example.com","enable":true}]}`,
		ClientStats: []xray.ClientTraffic{
			{Email: "keep@example.com", Enable: true},
			{Email: "quota@example.com", Enable: false},
		},
	}
	if err := prepareInboundClients(inbound); err != nil {
		t.Fatalf("prepare failed: %v", err)
	}
	var got struct {
		Clients []map[string]interface{} `json:"clients"`
	}
	if err := json.Unmarshal([]byte(inbound.Settings), &got); err != nil {
		t.Fatalf("bad settings: %v", err)
	}
	if len(got.Clients) != 1 || got.Clients[0]["email"] != "keep@example.com" {
		t.Fatalf("unexpected clients: %+v", got.Clients)
	}
	if _, ok := got.Clients[0]["totalGB"]; ok {
		t.Fatalf("x-ui-only field must be stripped: %+v", got.Clients[0])
	}
}

func TestBuildInboundReloadPayloadDropsDisabledClient(t *testing.T) {
	inbound := &model.Inbound{
		Port:     10000,
		Protocol: "vmess",
		Tag:      "inbound-10000",
		Settings: `{"clients":[{"id":"a","email":"on@example.com","enable":true},{"id":"b","email":"off@example.com","enable":false}]}`,
	}
	payload, err := buildInboundReloadPayload(inbound, nil)
	if err != nil {
		t.Fatalf("payload failed: %v", err)
	}
	if strings.Contains(string(payload), "off@example.com") {
		t.Fatalf("disabled client leaked into hot reload payload: %s", payload)
	}
	if !strings.Contains(string(payload), "on@example.com") {
		t.Fatalf("enabled client missing from payload: %s", payload)
	}
}

func TestLimitsStillBlock(t *testing.T) {
	now := int64(1000)
	old := &xray.ClientTraffic{Up: 100, Down: 100}
	if !limitsStillBlock(old, &model.Client{TotalGB: 150}, now) {
		t.Fatal("over-quota client must stay blocked")
	}
	if limitsStillBlock(old, &model.Client{TotalGB: 500}, now) {
		t.Fatal("client within the raised quota must not be kept blocked")
	}
	if !limitsStillBlock(old, &model.Client{ExpiryTime: 500}, now) {
		t.Fatal("expired client must stay blocked")
	}
	if limitsStillBlock(old, &model.Client{ExpiryTime: 5000}, now) {
		t.Fatal("client with a future expiry must not be kept blocked")
	}
}
