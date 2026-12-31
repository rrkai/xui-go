package xray

import "testing"

func TestParseBinaryVersionOutput(t *testing.T) {
	cases := []struct {
		name   string
		output string
		want   string
	}{
		{
			name:   "custom rust",
			output: "Xray-Rs v26.99 (Xray, Penetrates Everything.) Custom (rust xray-rs 0.1.0 linux/amd64)\n",
			want:   "Xray-Rs v26.99",
		},
		{
			name:   "custom go",
			output: "Xray-Go v26.99 (Xray, Penetrates Everything.) Custom (go1.26 linux/amd64)\n",
			want:   "Xray-Go v26.99",
		},
		{
			name:   "upstream",
			output: "Xray 26.6.27 (Xray, Penetrates Everything.) 1234567 (go1.26 linux/amd64)\n",
			want:   "26.6.27",
		},
		{
			name:   "legacy custom go",
			output: "Xray Go26.6.27-1 (Xray, Penetrates Everything.) 1234567 (go1.26 linux/amd64)\n",
			want:   "Go26.6.27-1",
		},
		{
			name:   "empty",
			output: "",
			want:   "Unknown",
		},
		{
			name:   "single token",
			output: "Xray\n",
			want:   "Unknown",
		},
	}
	for _, tc := range cases {
		if got := parseBinaryVersionOutput([]byte(tc.output)); got != tc.want {
			t.Fatalf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
