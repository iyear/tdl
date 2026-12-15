package dl

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gotd/td/tg"
	"go.uber.org/zap"

	"github.com/iyear/tdl/core/logctx"
	"github.com/iyear/tdl/core/tmedia"
)

type VideoQuality int

const OriginalVideoQuality VideoQuality = 0

func (q *VideoQuality) Set(value string) error {
	input := strings.ToLower(strings.TrimSpace(value))
	if input == "original" {
		*q = OriginalVideoQuality
		return nil
	}

	pixels, err := strconv.Atoi(strings.TrimSuffix(input, "p"))
	if err != nil || pixels <= 0 || strings.HasPrefix(input, "+") {
		return fmt.Errorf("expected a resolution such as 480p or original, got %q", value)
	}
	*q = VideoQuality(pixels)
	return nil
}

func (q VideoQuality) String() string {
	if q == OriginalVideoQuality {
		return "original"
	}
	return strconv.Itoa(int(q)) + "p"
}

func (VideoQuality) Type() string { return "quality" }

type media struct {
	*tmedia.Media
	mime      string
	shortEdge int
}

type mediaSelector struct {
	quality           VideoQuality
	allowAlternatives func() bool
}

func newMediaSelector(ctx context.Context, api *tg.Client, quality VideoQuality) mediaSelector {
	return mediaSelector{
		quality: quality,
		allowAlternatives: sync.OnceValue(func() bool {
			configCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			cfg, err := api.HelpGetAppConfig(configCtx, 0)
			if err != nil {
				logctx.From(ctx).Warn("Could not load Telegram video settings, using original files", zap.Error(err))
				return false
			}
			return allowsVideoAlternatives(cfg)
		}),
	}
}

func allowsVideoAlternatives(cfg tg.HelpAppConfigClass) bool {
	app, ok := cfg.(*tg.HelpAppConfig)
	if !ok {
		return false
	}
	obj, ok := app.Config.(*tg.JSONObject)
	if !ok {
		return false
	}
	for _, setting := range obj.Value {
		if setting.Key == "video_ignore_alt_documents" {
			ignore, ok := setting.Value.(*tg.JSONBool)
			return ok && !ignore.Value
		}
	}
	return true
}

// selectMedia chooses a Telegram-provided variant of the extracted media.
func (s mediaSelector) selectMedia(raw tg.MessageMediaClass, item *tmedia.Media) *media {
	if invoice, ok := raw.(*tg.MessageMediaInvoice); ok {
		if extended, ok := invoice.ExtendedMedia.(*tg.MessageExtendedMedia); ok {
			return s.selectMedia(extended.Media, item)
		}
	}
	doc, ok := raw.(*tg.MessageMediaDocument)
	if !ok {
		return &media{Media: item, mime: "image/jpeg"}
	}
	primary := doc.Document.(*tg.Document) // already checked by tmedia.GetMedia

	selected := primary
	resolution, isVideo := videoShortEdge(primary)
	if (isVideo || doc.Video || strings.HasPrefix(primary.MimeType, "video/")) && s.quality > 0 {
		for _, alt := range doc.AltDocuments {
			candidate, ok := alt.(*tg.Document)
			if !ok || candidate == nil || candidate.ID == 0 || candidate.ID == primary.ID || candidate.Size <= 0 {
				continue
			}
			// AltDocuments can also contain HLS playlists and storyboard files.
			switch candidate.MimeType {
			case "application/x-mpegurl", "application/x-tgstoryboard", "application/x-tgstoryboardmap":
				continue
			}
			pixels, isVideo := videoShortEdge(candidate)
			if !isVideo || pixels == 0 {
				continue
			}
			if resolution == 0 || preferVideoResolution(pixels, resolution, int(s.quality)) ||
				(pixels == resolution && candidate.Size < selected.Size) {
				selected, resolution = candidate, pixels
			}
		}
	}

	if selected != primary && !s.allowAlternatives() {
		selected = primary
		resolution, _ = videoShortEdge(primary)
	}

	if selected != primary {
		originalName := item.Name
		item, _ = tmedia.GetDocumentInfo(&tg.MessageMediaDocument{Document: selected})
		base := strings.TrimSuffix(originalName, filepath.Ext(originalName))
		item.Name = fmt.Sprintf("%s_%dp%s", base, resolution, filepath.Ext(item.Name))
	}
	return &media{Media: item, mime: selected.MimeType, shortEdge: resolution}
}

func videoShortEdge(doc *tg.Document) (int, bool) {
	for _, attr := range doc.Attributes {
		if video, ok := attr.(*tg.DocumentAttributeVideo); ok {
			if video.W <= 0 || video.H <= 0 {
				return 0, true
			}
			return min(video.W, video.H), true
		}
	}
	return 0, false
}

func preferVideoResolution(candidate, current, target int) bool {
	if candidate <= target {
		return current > target || candidate > current
	}
	return current > target && candidate < current
}
