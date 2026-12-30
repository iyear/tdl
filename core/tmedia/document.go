package tmedia

import (
	"strconv"
	"strings"
	"unicode"

	"github.com/gabriel-vasile/mimetype"
	"github.com/gotd/td/tg"
)

func GetDocumentInfo(doc *tg.MessageMediaDocument) (*Media, bool) {
	d, ok := doc.Document.(*tg.Document)
	if !ok {
		return nil, false
	}

	return &Media{
		InputFileLoc: &tg.InputDocumentFileLocation{
			ID:            d.ID,
			AccessHash:    d.AccessHash,
			FileReference: d.FileReference,
		},
		Name: GetDocumentName(d),
		Size: d.Size,
		DC:   d.DCID,
		Date: int64(d.Date),
	}, true
}

func GetDocumentName(doc *tg.Document) string {
	for _, attr := range doc.Attributes {
		name, ok := attr.(*tg.DocumentAttributeFilename)
		if ok {
			if cleaned := sanitizeFileName(name.FileName); cleaned != "" {
				return cleaned
			}
			break // fall back to the ID-based name below
		}
	}

	// #185: stable file name so --skip-same can work
	mime := mimetype.Lookup(doc.MimeType)
	ext := ".unknown"
	if mime != nil {
		ext = mime.Extension()
	}
	return strconv.FormatInt(doc.ID, 10) + ext
}

// sanitizeFileName removes control characters from a document file name.
//
// Telegram does not validate file names uploaded by clients, so a name may
// contain invisible control characters such as NUL or TAB (#1154). They
// break extension filters like `Media.Name endsWith ".zip"` and cannot be
// used in a file name on Windows.
func sanitizeFileName(name string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name)
}
