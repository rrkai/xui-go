package xray

import (
	"strings"
	"testing"
)

func TestValidateRoutingRules(t *testing.T) {
	cases := []struct {
		name     string
		rules    []string
		balancer map[string]bool
		wantErr  string
	}{
		{"valid", []string{`{"type":"field","outboundTag":"direct","ip":["10.0.0.0/8"],"ruleTag":"a"}`, `{"type":"field","outboundTag":"blocked","domain":["regexp:^ads\\."],"ruleTag":"b"}`}, nil, ""},
		{"bad cidr", []string{`{"type":"field","outboundTag":"direct","ip":["999.1.1.1/8"]}`}, nil, "invalid"},
		{"bad domain regexp", []string{`{"type":"field","outboundTag":"direct","domain":["regexp:("]}`}, nil, "regexp"},
		{"bad attrs regexp", []string{`{"type":"field","outboundTag":"direct","attrs":{":method":"("}}`}, nil, "attrs"},
		{"no condition", []string{`{"type":"field","outboundTag":"direct"}`}, nil, "no effective fields"},
		{"no target", []string{`{"type":"field","network":"tcp"}`}, nil, "invalid"},
		{"missing balancer", []string{`{"type":"field","balancerTag":"lb","network":"tcp"}`}, nil, "balancer lb not found"},
		{"known balancer", []string{`{"type":"field","balancerTag":"lb","network":"tcp"}`}, map[string]bool{"lb": true}, ""},
		{"duplicate tag", []string{`{"type":"field","outboundTag":"direct","network":"tcp","ruleTag":"x"}`, `{"type":"field","outboundTag":"direct","network":"udp","ruleTag":"x"}`}, nil, "duplicate ruleTag"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			jsons := make([][]byte, 0, len(tc.rules))
			for _, r := range tc.rules {
				jsons = append(jsons, []byte(r))
			}
			err := ValidateRoutingRules(jsons, tc.balancer)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("want error containing %q, got %v", tc.wantErr, err)
			}
		})
	}
}
