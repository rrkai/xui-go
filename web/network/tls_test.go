package network

import "testing"

func TestServerNameAllowed(t *testing.T) {
	tests := []struct {
		serverName, domain string
		want               bool
	}{
		{"Panel.Example.COM", "panel.example.com", true},
		{"other.example.com", "panel.example.com", false},
		// an IP domain is reached without SNI, and some clients send it
		{"", "203.0.113.7", true},
		{"203.0.113.7", "203.0.113.7", true},
		{"2001:db8::1", "[2001:db8::1]", true},
		{"other.example.com", "203.0.113.7", false},
	}
	for _, test := range tests {
		if got := serverNameAllowed(test.serverName, test.domain); got != test.want {
			t.Errorf("serverNameAllowed(%q, %q) = %v, want %v", test.serverName, test.domain, got, test.want)
		}
	}
}
