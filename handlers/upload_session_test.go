package handlers

import (
	"strings"
	"testing"
)

func TestParseContentRange(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		header    string
		wantStart int64
		wantEnd   int64
		wantTotal int64
		wantErr   bool
	}{
		{name: "first chunk", header: "bytes 0-9/25", wantStart: 0, wantEnd: 9, wantTotal: 25},
		{name: "middle chunk", header: "bytes 10-19/25", wantStart: 10, wantEnd: 19, wantTotal: 25},
		{name: "single byte range", header: "bytes 5-5/10", wantStart: 5, wantEnd: 5, wantTotal: 10},
		{name: "missing prefix", header: "0-9/25", wantErr: true},
		{name: "wrong unit", header: "items 0-9/25", wantErr: true},
		{name: "empty header", header: "", wantErr: true},
		{name: "missing total", header: "bytes 0-9", wantErr: true},
		{name: "non-numeric values", header: "bytes a-b/c", wantErr: true},
		{name: "end before start", header: "bytes 9-0/25", wantErr: true},
		{name: "negative start", header: "bytes -1-9/25", wantErr: true},
		{name: "zero total", header: "bytes 0-0/0", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			start, end, total, err := parseContentRange(tt.header)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("parseContentRange(%q) err = nil, want error", tt.header)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseContentRange(%q) err = %v, want nil", tt.header, err)
			}
			if start != tt.wantStart || end != tt.wantEnd || total != tt.wantTotal {
				t.Errorf("parseContentRange(%q) = (%d, %d, %d), want (%d, %d, %d)",
					tt.header, start, end, total, tt.wantStart, tt.wantEnd, tt.wantTotal)
			}
		})
	}
}

func TestParseChunkChecksum(t *testing.T) {
	t.Parallel()

	validDigest := strings.Repeat("ab", 32)

	tests := []struct {
		name    string
		header  string
		want    string
		wantErr bool
	}{
		{name: "valid lowercase digest", header: "sha256:" + validDigest, want: validDigest},
		{name: "valid uppercase digest", header: "sha256:" + strings.ToUpper(validDigest), want: strings.ToUpper(validDigest)},
		{name: "empty header", header: "", wantErr: true},
		{name: "missing prefix", header: validDigest, wantErr: true},
		{name: "other algorithm", header: "md5:" + validDigest, wantErr: true},
		{name: "digest too short", header: "sha256:abcd", wantErr: true},
		{name: "digest too long", header: "sha256:" + validDigest + "00", wantErr: true},
		{name: "non-hex digest of correct length", header: "sha256:" + strings.Repeat("zz", 32), wantErr: true},
		{name: "prefix only", header: "sha256:", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseChunkChecksum(tt.header)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("parseChunkChecksum(%q) err = nil, want error", tt.header)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseChunkChecksum(%q) err = %v, want nil", tt.header, err)
			}
			if got != tt.want {
				t.Errorf("parseChunkChecksum(%q) = %q, want %q", tt.header, got, tt.want)
			}
		})
	}
}
