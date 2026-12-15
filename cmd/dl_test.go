package cmd

import (
	"bytes"
	"strings"
	"testing"

	"github.com/fatih/color"
	"github.com/stretchr/testify/require"
)

func TestDownloadQualityHelp(t *testing.T) {
	previousNoColor := color.NoColor
	color.NoColor = true
	t.Cleanup(func() { color.NoColor = previousNoColor })

	root := New()
	var output bytes.Buffer
	root.SetOut(&output)
	for _, args := range [][]string{{}, {"--help"}} {
		output.Reset()
		root.SetArgs(args)
		require.NoError(t, root.Execute())
		require.NotContains(t, output.String(), "--video-quality")
	}
	require.Nil(t, root.Flags().Lookup("video-quality"))
	require.Nil(t, root.PersistentFlags().Lookup("video-quality"))

	for _, args := range [][]string{{"dl", "--help"}, {"dl", "-h"}} {
		output.Reset()
		root.SetArgs(args)
		require.NoError(t, root.Execute())
		_, flags, found := strings.Cut(output.String(), "\nFlags:\n")
		require.True(t, found, "local Flags section missing")
		flags, global, found := strings.Cut(flags, "\nGlobal Flags:")
		require.True(t, found, "Global Flags section missing")
		require.Contains(t, flags, "--video-quality")
		require.Contains(t, flags, "default original")
		require.NotContains(t, global, "--video-quality")
		require.Equal(t, 1, strings.Count(output.String(), "--video-quality"))
	}

	output.Reset()
	root.SetArgs([]string{"upload", "--help"})
	require.NoError(t, root.Execute())
	require.NotContains(t, output.String(), "--video-quality")
}
