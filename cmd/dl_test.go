package cmd

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDownloadQualityHelp(t *testing.T) {
	root := New()
	var output bytes.Buffer
	root.SetOut(&output)
	root.SetArgs([]string{})
	require.NoError(t, root.Execute())
	require.Contains(t, output.String(), "--video-quality 720p")
	require.Nil(t, root.PersistentFlags().Lookup("video-quality"))

	output.Reset()
	root.SetArgs([]string{"dl", "--help"})
	require.NoError(t, root.Execute())
	require.Contains(t, output.String(), "--video-quality")
	require.Contains(t, output.String(), "default original")
}
