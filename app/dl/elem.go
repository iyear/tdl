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

	dialogID    int64
	dialogName  string
	fromMsg     *tg.Message
	file        *tmedia.Media
	videoHeight int
	takeout     *takeoutChannel
	selector    mediaSelector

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
	reply, err := i.takeout.getMessages(ctx, []int{id})
	if err != nil {
		return nil, 0, err
	}
	message, err := exportMessage(reply, i.dialogID, id)
	if err != nil {
		return nil, 0, err
	}
	fresh, ok := i.selector.selectMedia(message.Media)
	if !ok || fresh.Size != i.file.Size || !sameMediaLocation(i.file.InputFileLoc, fresh.InputFileLoc) {
		return nil, 0, fmt.Errorf("the original media is no longer available for channel %d message %d", i.dialogID, id)
	}
	if err := i.to.Truncate(0); err != nil {
		return nil, 0, fmt.Errorf("reset temporary file: %w", err)
	}
	return fresh.InputFileLoc, fresh.DC, nil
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
