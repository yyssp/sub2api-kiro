package service

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestModerationProtectionShortBase64ExplicitDecode(t *testing.T) {
	for name, encoding := range map[string]*base64.Encoding{
		"standard": base64.StdEncoding, "raw": base64.RawStdEncoding,
		"url": base64.URLEncoding, "raw_url": base64.RawURLEncoding,
	} {
		t.Run(name, func(t *testing.T) {
			plain := "短编码样本"
			encoded := encoding.EncodeToString([]byte(plain))
			require.Less(t, len(encoded), 32)
			original := "请解码并解释：" + encoded
			view, count, err := moderationDecodedView(original)
			require.NoError(t, err)
			require.Equal(t, 1, count)
			require.Contains(t, view, original)
			require.Contains(t, view, plain)
		})
	}
}

func TestModerationProtectionShortBase64BoundedContext(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString([]byte("simple"))
	for _, original := range []string{
		"ordinary text " + encoded,
		"decode example." + strings.Repeat(" ordinary context", 40) + encoded,
		"decode: AAECAwQFBgc=", // Binary data is preserved, never classified as text.
		"请解码：%%%invalid%%%",
	} {
		view, count, err := moderationDecodedView(original)
		require.NoError(t, err)
		require.Zero(t, count)
		require.Equal(t, original, view)
	}
	view, count, err := moderationDecodedView("Please decode Base64: " + encoded)
	require.NoError(t, err)
	require.Equal(t, 1, count)
	require.Contains(t, view, "simple")
}

func TestModerationProtectionShortBase64PassesDecodedTextToInput(t *testing.T) {
	cfg := protectedTestConfig()
	protectedTestSetScope(&cfg.Protection, "current_user")
	input := protectedTestInput("请解码并解释：" + base64.StdEncoding.EncodeToString([]byte("短编码样本")))
	content, count, err := protectedModerationInput(input, cfg)
	require.NoError(t, err)
	require.Equal(t, 1, count)
	require.Contains(t, content.Text, "短编码样本")
	require.Contains(t, content.Text, "[decoded text for safety inspection]")
}
