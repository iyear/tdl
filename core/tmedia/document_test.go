package tmedia

import (
	"testing"

	"github.com/gotd/td/tg"
	"github.com/stretchr/testify/require"
)

func TestGetDocumentName(t *testing.T) {
	for _, tt := range []struct {
		name     string
		filename string
		want     string
	}{
		{"control characters", "ar\x00chi\tve\x18\x19.z\u0085ip\x7f", "archive.zip"},
		{"visible Unicode", "日本語 résumé.zip", "日本語 résumé.zip"},
		{"only control characters", "\x00\t\x18\x19", "123.zip"},
		{"empty filename", "", "123.zip"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			doc := &tg.Document{
				ID:       123,
				MimeType: "application/zip",
				Attributes: []tg.DocumentAttributeClass{
					&tg.DocumentAttributeFilename{FileName: tt.filename},
				},
			}
			require.Equal(t, tt.want, GetDocumentName(doc))
			require.Equal(t, tt.filename, doc.Attributes[0].(*tg.DocumentAttributeFilename).FileName)
		})
	}
}
