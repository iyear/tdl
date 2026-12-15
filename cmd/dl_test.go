package cmd

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDownloadQualityHelp(t *testing.T) {
	root := New()
	var output bytes.Buffer
	root.SetOut(&output)
	for _, args := range [][]string{{}, {"--help"}} {
		output.Reset()
		root.SetArgs(args)
		require.NoError(t, root.Execute())
		_, flags, found := strings.Cut(output.String(), "Flags:\n")
		require.True(t, found)
		flags, _, _ = strings.Cut(flags, "\n\n")
		require.Regexp(t, `(?m)^ +--video-quality quality +preferred video resolution for dl .*720p.*\(default original\)$`, flags)
		require.Equal(t, 1, strings.Count(output.String(), "--video-quality"))
	}
	require.Nil(t, root.Flags().Lookup("video-quality"))
	require.Nil(t, root.PersistentFlags().Lookup("video-quality"))

	output.Reset()
	root.SetArgs([]string{"dl", "--help"})
	require.NoError(t, root.Execute())
	require.Equal(t, 1, strings.Count(output.String(), "--video-quality"))
	require.Contains(t, output.String(), "default original")

	output.Reset()
	root.SetArgs([]string{"upload", "--help"})
	require.NoError(t, root.Execute())
	require.NotContains(t, output.String(), "--video-quality")
}
