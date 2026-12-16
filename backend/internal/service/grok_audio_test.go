package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/xai"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestBuildGrokVoiceURL_UsesAPIDefaultForCLIProxyBase(t *testing.T) {
	account := &Account{
		Platform: PlatformGrok,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"base_url": xai.DefaultCLIBaseURL,
		},
	}
	url, err := buildGrokVoiceURL(account, nil, "tts")
	require.NoError(t, err)
	require.Equal(t, xai.DefaultBaseURL+"/tts", url)

	url, err = buildGrokVoiceURL(account, nil, "realtime")
	require.NoError(t, err)
	require.Equal(t, xai.DefaultBaseURL+"/realtime", url)
}

func TestBuildGrokVoiceURL_EmptyBaseFallsBackToAPI(t *testing.T) {
	account := &Account{
		Platform:    PlatformGrok,
		Type:        AccountTypeOAuth,
		Credentials: map[string]any{},
	}
	url, err := buildGrokVoiceURL(account, nil, "stt")
	require.NoError(t, err)
	require.Equal(t, xai.DefaultBaseURL+"/stt", url)
}

func TestBuildGrokVoiceURL_RequiresEndpoint(t *testing.T) {
	account := &Account{Platform: PlatformGrok, Type: AccountTypeOAuth}
	_, err := buildGrokVoiceURL(account, nil, "  ")
	require.Error(t, err)
}

func TestBuildGrokVoiceURL_EncodesCustomVoicePathSegments(t *testing.T) {
	account := &Account{Platform: PlatformGrok, Type: AccountTypeOAuth}
	got, err := buildGrokVoiceURL(account, nil, "custom-voices/nlbqfwie/audio")
	require.NoError(t, err)
	require.Equal(t, xai.DefaultBaseURL+"/custom-voices/nlbqfwie/audio", got)

	_, err = buildGrokVoiceURL(account, nil, "custom-voices/../audio")
	require.Error(t, err)
}

func TestForwardGrokVoice_RejectsNonGrok(t *testing.T) {
	svc := &OpenAIGatewayService{}
	_, err := svc.ForwardGrokVoice(context.Background(), nil, &Account{Platform: PlatformOpenAI}, "tts", []byte(`{}`), "application/json")
	require.Error(t, err)
	require.Contains(t, err.Error(), "not supported")
}

func TestAwaitGrokRealtimeAudioObservedReadsFlagAfterRelayExits(t *testing.T) {
	errCh := make(chan error, 1)
	var observed atomic.Bool
	go func() {
		observed.Store(true)
		errCh <- io.EOF
	}()
	got, err := awaitGrokRealtimeAudioObserved(errCh, &observed)
	require.ErrorIs(t, err, io.EOF)
	require.True(t, got, "audioObserved must be read after the relay returns, not before <-errCh")
}

func TestGrokRealtimeEventHasAudio(t *testing.T) {
	require.False(t, grokRealtimeEventHasAudio([]byte(`{"type":"session.created"}`)))
	require.False(t, grokRealtimeEventHasAudio([]byte(`{"type":"response.audio_transcript.delta","delta":"hi"}`)))
	require.False(t, grokRealtimeEventHasAudio([]byte(`{"type":"response.audio.delta","delta":""}`)))
	require.True(t, grokRealtimeEventHasAudio([]byte(`{"type":"response.audio.delta","delta":"abc"}`)))
	require.True(t, grokRealtimeEventHasAudio([]byte(`{"type":"response.output_audio.delta","audio":"abc"}`)))
}

func TestProxyGrokRealtimeConnAuditsBeforeForwardAndPreservesAudioObservation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	upstreamConn := &liveTestFrameConn{
		reads:  make(chan liveTestFrame, 8),
		writes: make(chan liveTestFrame, 8),
		closed: make(chan struct{}),
	}
	upstream := &GrokRealtimeUpstream{conn: upstreamConn}
	rejected := errors.New("realtime context rejected")
	var auditCalls atomic.Int32
	type proxyResult struct {
		audioObserved bool
		err           error
	}
	resultCh := make(chan proxyResult, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		client, err := coderws.Accept(w, r, nil)
		if err != nil {
			resultCh <- proxyResult{err: err}
			return
		}
		defer func() { _ = client.CloseNow() }()
		audioObserved, proxyErr := (&OpenAIGatewayService{}).ProxyGrokRealtimeConn(r.Context(), nil, client, upstream, func(_ context.Context, payload []byte) error {
			auditCalls.Add(1)
			if strings.Contains(string(payload), "reject context") {
				return NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, "blocked by audit", rejected)
			}
			return nil
		})
		resultCh <- proxyResult{audioObserved: audioObserved, err: proxyErr}
		var closeErr *OpenAIWSClientCloseError
		if errors.As(proxyErr, &closeErr) {
			_ = client.Close(closeErr.StatusCode(), closeErr.Reason())
		}
	}))
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	client, _, err := coderws.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	require.NoError(t, err)
	defer func() { _ = client.CloseNow() }()

	audioEvent := []byte(`{"type":"input_audio_buffer.append","audio":"YWJj"}`)
	require.NoError(t, client.Write(ctx, coderws.MessageText, audioEvent))
	upstreamAudio := <-upstreamConn.writes
	require.Equal(t, coderws.MessageText, upstreamAudio.messageType)
	require.JSONEq(t, string(audioEvent), string(upstreamAudio.payload))
	require.Zero(t, auditCalls.Load(), "audio-only events have no inspectable text")

	jsonBinaryEvent := []byte(`{"type":"conversation.item.create","item":{"type":"message","role":"user","content":[{"type":"input_text","text":"binary-json event"}]}}`)
	require.NoError(t, client.Write(ctx, coderws.MessageBinary, jsonBinaryEvent))
	jsonBinary := <-upstreamConn.writes
	require.Equal(t, coderws.MessageBinary, jsonBinary.messageType)
	require.Equal(t, jsonBinaryEvent, jsonBinary.payload)
	require.EqualValues(t, 1, auditCalls.Load())

	opaqueBinary := []byte{1, 2, 3}
	require.NoError(t, client.Write(ctx, coderws.MessageBinary, opaqueBinary))
	clientBinary := <-upstreamConn.writes
	require.Equal(t, coderws.MessageBinary, clientBinary.messageType)
	require.Equal(t, opaqueBinary, clientBinary.payload)
	require.EqualValues(t, 1, auditCalls.Load())

	blockedEvent := []byte(`{"type":"session.update","session":{"instructions":"reject context"}}`)
	require.NoError(t, client.Write(ctx, coderws.MessageText, blockedEvent))
	select {
	case frame := <-upstreamConn.writes:
		t.Fatalf("rejected context event was forwarded upstream: %s", frame.payload)
	case <-time.After(100 * time.Millisecond):
	}
	_, _, err = client.Read(ctx)
	var closeErr coderws.CloseError
	require.ErrorAs(t, err, &closeErr)
	require.Equal(t, coderws.StatusPolicyViolation, closeErr.Code)
	select {
	case result := <-resultCh:
		require.True(t, result.audioObserved, "previous audio must remain billable after a later context rejection")
		require.ErrorIs(t, result.err, rejected)
		require.EqualValues(t, 2, auditCalls.Load())
	case <-time.After(3 * time.Second):
		t.Fatal("Grok realtime relay did not stop after rejected context event")
	}
}

func TestForwardGrokVoice_RejectsUnknownEndpoint(t *testing.T) {
	svc := &OpenAIGatewayService{}
	_, err := svc.ForwardGrokVoice(context.Background(), nil, &Account{Platform: PlatformGrok}, "unknown", []byte(`{}`), "application/json")
	require.Error(t, err)
	require.Contains(t, err.Error(), "unsupported")
}
