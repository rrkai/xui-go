package service

import (
	"testing"

	"github.com/alireza0/x-ui/xray"
)

func TestStripDuplicateAPIInbound(t *testing.T) {
	cfg := &xray.Config{
		API: xray.APIConfig{Listen: "127.0.0.1:62789", Tag: "api"},
		InboundConfigs: []xray.InboundConfig{
			{Tag: "api", Port: 62789, Protocol: "tunnel"},
			{Tag: "vless-1", Port: 10000, Protocol: "vless"},
		},
	}
	stripDuplicateAPIInbound(cfg)
	if len(cfg.InboundConfigs) != 1 || cfg.InboundConfigs[0].Tag != "vless-1" {
		t.Fatalf("inbounds = %+v, want only vless-1", cfg.InboundConfigs)
	}

	noAPIListen := &xray.Config{
		API: xray.APIConfig{Tag: "api"},
		InboundConfigs: []xray.InboundConfig{
			{Tag: "api", Port: 62789, Protocol: "tunnel"},
		},
	}
	stripDuplicateAPIInbound(noAPIListen)
	if len(noAPIListen.InboundConfigs) != 1 {
		t.Fatal("api inbound must be kept when api.listen is not configured")
	}

	otherPortAndTag := &xray.Config{
		API: xray.APIConfig{Listen: "[::1]:62789", Tag: "api"},
		InboundConfigs: []xray.InboundConfig{
			{Tag: "api", Port: 62790, Protocol: "tunnel"},
			{Tag: "other", Port: 62789, Protocol: "tunnel"},
		},
	}
	stripDuplicateAPIInbound(otherPortAndTag)
	if len(otherPortAndTag.InboundConfigs) != 2 {
		t.Fatal("non-matching inbounds must be kept")
	}
}
