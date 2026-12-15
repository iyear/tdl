package dl

import (
	"testing"

	"github.com/gotd/td/tg"
	"github.com/stretchr/testify/require"

	"github.com/iyear/tdl/core/tmedia"
	"github.com/iyear/tdl/pkg/tmessage"
)

func TestSelectVideoQuality(t *testing.T) {
	video := func(id int64, name string, width, height int, size int64) *tg.Document {
		return &tg.Document{
			ID:            id,
			AccessHash:    id + 100,
			FileReference: []byte{byte(id)},
			DCID:          int(id),
			Size:          size,
			MimeType:      "video/mp4",
			Attributes: []tg.DocumentAttributeClass{
				&tg.DocumentAttributeFilename{FileName: name},
				&tg.DocumentAttributeVideo{W: width, H: height},
			},
		}
	}
	primary := video(1, "clip.mov", 1920, 1080, 1000)
	primary.MimeType = "video/quicktime"
	landscape480 := video(2, "alternative.mp4", 854, 480, 600)
	portrait480 := video(3, "alternative.mp4", 480, 854, 500)
	video360 := video(4, "alternative.mp4", 640, 360, 250)
	video720 := video(5, "alternative.mp4", 1280, 720, 800)
	invalid := video(6, "alternative.mp4", 0, 480, 100)
	hls := video(8, "playlist.m3u8", 854, 480, 10)
	hls.MimeType = "application/x-mpegurl"
	storyboard := video(9, "storyboard", 854, 480, 10)
	storyboard.MimeType = "application/x-tgstoryboard"
	storyboardMap := video(10, "storyboardmap", 854, 480, 10)
	storyboardMap.MimeType = "application/x-tgstoryboardmap"
	genericVideo := video(11, "alternative.mp4", 854, 480, 600)
	genericVideo.MimeType = "application/octet-stream"
	attachment := &tg.Document{
		ID: 7, Size: 20, MimeType: "application/pdf",
		Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeFilename{FileName: "notes.pdf"}},
	}
	for _, tt := range []struct {
		name           string
		primary        *tg.Document
		alternatives   []tg.DocumentClass
		quality        VideoQuality
		ignoreVariants bool
		want           *tg.Document
		wantName       string
		wantPixels     int
	}{
		{"default uses primary", primary, []tg.DocumentClass{video360, landscape480, video720}, VideoQuality(0), false, primary, "clip.mov", 1080},
		{"exact 480p", primary, []tg.DocumentClass{video360, landscape480, video720}, 480, false, landscape480, "clip_480p.mp4", 480},
		{"portrait 480p", primary, []tg.DocumentClass{portrait480}, 480, false, portrait480, "clip_480p.mp4", 480},
		{"same resolution picks smaller file", primary, []tg.DocumentClass{landscape480, portrait480}, 480, false, portrait480, "clip_480p.mp4", 480},
		{"highest below target even when higher is closer", primary, []tg.DocumentClass{video720, video360, landscape480}, 700, false, landscape480, "clip_480p.mp4", 480},
		{"lowest above target", primary, []tg.DocumentClass{video720, landscape480, invalid}, 300, false, landscape480, "clip_480p.mp4", 480},
		{"explicit 720p", primary, []tg.DocumentClass{landscape480, video720}, 720, false, video720, "clip_720p.mp4", 720},
		{"primary can match target", video720, []tg.DocumentClass{landscape480}, 720, false, video720, "alternative.mp4", 720},
		{"primary requested", primary, []tg.DocumentClass{landscape480}, OriginalVideoQuality, false, primary, "clip.mov", 1080},
		{"alternatives disabled by Telegram", primary, []tg.DocumentClass{landscape480}, 480, true, primary, "clip.mov", 1080},
		{"single quality", primary, nil, 480, false, primary, "clip.mov", 1080},
		{"ignore non-video alternatives", primary, []tg.DocumentClass{hls, storyboard, storyboardMap, attachment}, 480, false, primary, "clip.mov", 1080},
		{"prefer video over non-video alternatives", primary, []tg.DocumentClass{hls, landscape480, storyboard, storyboardMap}, 480, false, landscape480, "clip_480p.mp4", 480},
		{"video attributes with generic MIME", primary, []tg.DocumentClass{genericVideo}, 480, false, genericVideo, "clip_480p.mp4", 480},
		{"non-video attachment", attachment, []tg.DocumentClass{landscape480}, 480, false, attachment, "notes.pdf", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			selector := mediaSelector{
				quality: tt.quality,
				allowAlternatives: func() bool {
					return !tt.ignoreVariants
				},
			}
			raw := &tg.MessageMediaDocument{
				Document: tt.primary, AltDocuments: tt.alternatives,
			}
			original, ok := tmedia.ExtractMedia(raw)
			require.True(t, ok)
			item := selector.selectMedia(raw, original)
			require.Equal(t, tt.wantName, item.Name)
			require.Equal(t, tt.wantPixels, item.shortEdge)
			require.Equal(t, tt.want.MimeType, item.mime)
			require.Equal(t, tt.want.Size, item.Size)
			require.Equal(t, tt.want.DCID, item.DC)
			require.Equal(t, &tg.InputDocumentFileLocation{
				ID: tt.want.ID, AccessHash: tt.want.AccessHash, FileReference: tt.want.FileReference,
			}, item.InputFileLoc)
		})
	}
}

func TestVideoQualityOptionAndResumeKey(t *testing.T) {
	var quality VideoQuality
	require.Equal(t, "original", quality.String())
	dialogs := []*tmessage.Dialog{{Peer: &tg.InputPeerChannel{ChannelID: 10}, Messages: []int{20}}}
	defaultKey := fingerprint(dialogs, quality)
	require.Equal(t, defaultKey, fingerprint(dialogs, VideoQuality(0)))
	require.Len(t, defaultKey, 64)

	require.NoError(t, quality.Set("720p"))
	require.Equal(t, "720p", quality.String())
	for _, value := range []string{"720", " 720P "} {
		require.NoError(t, quality.Set(value))
		require.Equal(t, VideoQuality(720), quality)
	}
	for _, value := range []string{"", "0p", "-1", "+1", "hd", "720pp", "1.5p"} {
		require.Error(t, quality.Set(value), value)
	}
	require.Equal(t, defaultKey+"-video-720p", fingerprint(dialogs, quality))

	require.NoError(t, quality.Set("original"))
	require.Equal(t, defaultKey, fingerprint(dialogs, quality))
}
