package consts

import (
	"path/filepath"
	"testing"
)

func TestResolveDataDir(t *testing.T) {
	home := t.TempDir()
	override := filepath.Join(t.TempDir(), "custom-data")

	tests := []struct {
		name     string
		override string
		want     string
	}{
		{
			name: "legacy default",
			want: filepath.Join(home, ".tdl"),
		},
		{
			name:     "environment override",
			override: override,
			want:     override,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := resolveDataDir(home, tt.override); got != tt.want {
				t.Fatalf("resolveDataDir(%q, %q) = %q, want %q", home, tt.override, got, tt.want)
			}
		})
	}
}
