package service

import "testing"

func TestPanelIdentityShouldRotate(t *testing.T) {
	tests := []struct {
		name    string
		stored  panelHostMark
		current panelHostMark
		want    bool
	}{
		{
			name:    "same host same address",
			stored:  panelHostMark{Device: "m:a", IP: "1.1.1.1"},
			current: panelHostMark{Device: "m:a", IP: "1.1.1.1"},
			want:    false,
		},
		{
			name:    "same host new address",
			stored:  panelHostMark{Device: "m:a", IP: "1.1.1.1"},
			current: panelHostMark{Device: "m:a", IP: "2.2.2.2"},
			want:    false,
		},
		{
			name:    "different host same address",
			stored:  panelHostMark{Device: "m:a", IP: "1.1.1.1"},
			current: panelHostMark{Device: "m:b", IP: "1.1.1.1"},
			want:    false,
		},
		{
			name:    "different host different address",
			stored:  panelHostMark{Device: "m:a", IP: "1.1.1.1"},
			current: panelHostMark{Device: "m:b", IP: "2.2.2.2"},
			want:    true,
		},
		{
			name:    "legacy mark without device",
			stored:  panelHostMark{IP: "1.1.1.1"},
			current: panelHostMark{Device: "m:b", IP: "2.2.2.2"},
			want:    false,
		},
		{
			name:    "address unavailable",
			stored:  panelHostMark{Device: "m:a", IP: "1.1.1.1"},
			current: panelHostMark{Device: "m:b"},
			want:    false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := panelIdentityShouldRotate(tt.stored, tt.current); got != tt.want {
				t.Fatalf("panelIdentityShouldRotate() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPanelIdentityConflictIsClone(t *testing.T) {
	tests := []struct {
		name   string
		local  string
		remote string
		want   bool
	}{
		{name: "same machine", local: "m:a", remote: "m:a", want: false},
		{name: "different machine", local: "m:a", remote: "m:b", want: true},
		{name: "remote has no fingerprint", local: "m:a", remote: "", want: false},
		{name: "local has no fingerprint", local: "", remote: "m:b", want: false},
		{name: "both unknown", local: "", remote: "", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := panelIdentityConflictIsClone(tt.local, tt.remote); got != tt.want {
				t.Fatalf("panelIdentityConflictIsClone() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPanelHostMarkText(t *testing.T) {
	if got := panelHostMarkText(panelHostMark{}); got != "unknown" {
		t.Fatalf("empty mark text = %q", got)
	}
	if got := panelHostMarkText(panelHostMark{Device: "m:a", IP: "1.1.1.1"}); got != "m:a/1.1.1.1" {
		t.Fatalf("mark text = %q", got)
	}
}
