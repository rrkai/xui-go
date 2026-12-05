package xray

import (
	"encoding/json"
	"testing"

	"github.com/alireza0/x-ui/config"
)

const testUUID = "11111111-2222-3333-4444-555555555555"

func inboundFor(t *testing.T, raw string) *InboundConfig {
	t.Helper()
	config := new(InboundConfig)
	if err := json.Unmarshal([]byte(raw), config); err != nil {
		t.Fatalf("bad fixture: %v\n%s", err, raw)
	}
	return config
}

func outboundFor(t *testing.T, raw string) *OutboundConfig {
	t.Helper()
	config := new(OutboundConfig)
	if err := json.Unmarshal([]byte(raw), config); err != nil {
		t.Fatalf("bad fixture: %v\n%s", err, raw)
	}
	return config
}

func TestCoreCheckInbounds(t *testing.T) {
	vlessTCP := func(settings, stream string) string {
		return `{"listen":"0.0.0.0","port":443,"protocol":"vless","tag":"in","settings":` + settings + `,"streamSettings":` + stream + `}`
	}
	clients := `"clients":[{"id":"` + testUUID + `"}]`
	tests := []struct {
		name      string
		bad, good string
	}{
		{"unknown transport network", vlessTCP(`{`+clients+`,"decryption":"none"}`, `{"network":"bogus"}`),
			vlessTCP(`{`+clients+`,"decryption":"none"}`, `{"network":"tcp"}`)},
		{"Vision testseed with a zero bound", vlessTCP(`{`+clients+`,"decryption":"none","testseed":[900,0,900,256]}`, `{"network":"tcp"}`),
			vlessTCP(`{`+clients+`,"decryption":"none","testseed":[0,500,0,256]}`, `{"network":"tcp"}`)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := CheckInboundForCore(inboundFor(t, test.bad)); err == nil {
				t.Error("accepted an inbound the core refuses")
			} else {
				t.Log(err)
			}
			if err := CheckInboundForCore(inboundFor(t, test.good)); err != nil {
				t.Errorf("refused an inbound the core takes: %v", err)
			}
		})
	}
}

func TestCoreCheckOutbounds(t *testing.T) {
	freedom := func(stream string) string {
		return `{"protocol":"freedom","tag":"out","settings":{},"streamSettings":` + stream + `}`
	}
	if err := CheckOutboundForCore(outboundFor(t, freedom(`{"network":"bogus"}`))); err == nil {
		t.Error("accepted an outbound the core refuses")
	} else {
		t.Log(err)
	}
	if err := CheckOutboundForCore(outboundFor(t, freedom(`{"network":"tcp"}`))); err != nil {
		t.Errorf("refused an outbound the core takes: %v", err)
	}
}

// template is the panel's default settings template with one section set.
func template(t *testing.T, key, value string) []byte {
	t.Helper()
	var parsed map[string]json.RawMessage
	if err := json.Unmarshal([]byte(config.GetDefaultXrayTemplate()), &parsed); err != nil {
		t.Fatalf("default template: %v", err)
	}
	if key != "" {
		parsed[key] = json.RawMessage(value)
	}
	raw, _ := json.Marshal(parsed)
	return raw
}

func TestCheckTemplateForCore(t *testing.T) {
	tests := []struct {
		name      string
		key       string
		bad, good string
	}{
		{"DNS server query strategy against the global one", "dns",
			`{"queryStrategy":"UseIPv4","servers":[{"address":"1.1.1.1","queryStrategy":"UseIPv6"}]}`,
			`{"queryStrategy":"UseIPv4","servers":[{"address":"1.1.1.1","queryStrategy":"UseIPv4"}]}`},
		{"FakeDNS pool larger than its range", "fakeDns", `[{"ipPool":"198.18.0.0/24","poolSize":65535}]`,
			`[{"ipPool":"198.18.0.0/16","poolSize":65535}]`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := CheckTemplateForCore(template(t, test.key, test.bad)); err == nil {
				t.Error("accepted a template the core refuses")
			} else {
				t.Log(err)
			}
			if err := CheckTemplateForCore(template(t, test.key, test.good)); err != nil {
				t.Errorf("refused a template the core takes: %v", err)
			}
		})
	}
	if err := CheckTemplateForCore(template(t, "", "")); err != nil {
		t.Errorf("refused the default template: %v", err)
	}
}
