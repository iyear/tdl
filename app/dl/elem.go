package dl

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/gotd/td/tg"

	"github.com/iyear/tdl/core/downloader"
	"github.com/iyear/tdl/core/tmedia"
)

type iterElem struct {
	id         int // tracker id for progress tracking
	logicalPos int // logical position for resume/finished tracking

	dialogID   int64
	dialogName string
	fromMsg    *tg.Message
	file       *tmedia.Media
	takeout    *takeoutDialog

	to *os.File

	opts Options
}

func (i *iterElem) File() downloader.File { return i }

func (i *iterElem) To() io.WriterAt { return i.to }

func (i *iterElem) AsTakeout() bool { return i.opts.Takeout }

func (i *iterElem) Location() tg.InputFileLocationClass { return i.file.InputFileLoc }

func (i *iterElem) Name() string { return i.file.Name }

func (i *iterElem) Size() int64 { return i.file.Size }

func (i *iterElem) DC() int { return i.file.DC }

func (i *iterElem) RefreshFileReference(ctx context.Context) (tg.InputFileLocationClass, int, error) {
	if i.takeout == nil {
		return nil, 0, nil
	}
	id := i.fromMsg.ID
	message, err := i.takeout.refreshMessage(ctx, id)
	if err != nil {
		return nil, 0, err
	}
	fresh, ok := tmedia.ExtractMedia(matchingDocument(message.Media, i.file.InputFileLoc))
	if !ok || fresh.Size != i.file.Size || !sameMediaLocation(i.file.InputFileLoc, fresh.InputFileLoc) {
		return nil, 0, fmt.Errorf("the original media is no longer available for %s message %d", i.takeout.description(), id)
	}
	if err := i.to.Truncate(0); err != nil {
		return nil, 0, fmt.Errorf("reset temporary file: %w", err)
	}
	return fresh.InputFileLoc, fresh.DC, nil
}

// Telegram may change the order of documents when a reference expires.
// Match the original document ID, then check its size and location before retrying.
func matchingDocument(raw tg.MessageMediaClass, location tg.InputFileLocationClass) tg.MessageMediaClass {
	if invoice, ok := raw.(*tg.MessageMediaInvoice); ok {
		if extended, ok := invoice.ExtendedMedia.(*tg.MessageExtendedMedia); ok {
			return matchingDocument(extended.Media, location)
		}
	}
	doc, ok := raw.(*tg.MessageMediaDocument)
	file, isDocument := location.(*tg.InputDocumentFileLocation)
	if ok && isDocument {
		for _, alt := range doc.AltDocuments {
			if candidate, ok := alt.(*tg.Document); ok && candidate != nil && candidate.ID == file.ID {
				return &tg.MessageMediaDocument{Document: alt}
			}
		}
	}
	return raw
}

func sameMediaLocation(old, fresh tg.InputFileLocationClass) bool {
	switch location := old.(type) {
	case *tg.InputDocumentFileLocation:
		newLocation, ok := fresh.(*tg.InputDocumentFileLocation)
		return ok && location.ID == newLocation.ID && location.ThumbSize == newLocation.ThumbSize
	case *tg.InputPhotoFileLocation:
		newLocation, ok := fresh.(*tg.InputPhotoFileLocation)
		return ok && location.ID == newLocation.ID && location.ThumbSize == newLocation.ThumbSize
	default:
		return false
	}
}
