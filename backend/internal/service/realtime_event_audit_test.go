package service

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	coderws "github.com/coder/websocket"
	"github.com/stretchr/testify/require"
)

func TestRealtimeRelaysRejectAmbiguousEventTypesBeforeAudit(t *testing.T) {
	for _, relay := range []string{"live", "grok"} {
		for _, event := range []struct {
			name string
			body string
		}{
			{"control_then_context", `{"type":"response.cancel","type":"session.update","session":{"instructions":"blocked context"}}`},
			{"context_then_control", `{"type":"session.update","type":"response.cancel","session":{"instructions":"blocked context"}}`},
			{"escaped_type", `{"type":"response.cancel","\u0074ype":"session.update","session":{"instructions":"blocked context"}}`},
		} {
			for _, messageType := range []coderws.MessageType{coderws.MessageText, coderws.MessageBinary} {
				t.Run(relay+"/"+event.name+"/"+messageType.String(), func(t *testing.T) {
					upstream := newLiveTestFrameConn()
					var auditCalls atomic.Int32
					audit := func(context.Context, []byte) error {
						auditCalls.Add(1)
						return nil
					}
					service := &OpenAIGatewayService{}
					var record *LiveCallRecord
					if relay == "live" {
						account := &Account{ID: 11, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"access_token": "test-token"}}
						record = &LiveCallRecord{CallID: "call_ambiguous", CallHash: hashLiveCallID("call_ambiguous"), AccountID: account.ID, Controller: LiveControllerPending, ExpiresAt: time.Now().Add(time.Minute)}
						cipher := newLiveAttestationCipher(&config.Config{JWT: config.JWTConfig{Secret: "live-ambiguous-event-test"}})
						var err error
						record.AttestationCiphertext, err = cipher.Encrypt(`{"v":1}`)
						require.NoError(t, err)
						store := &liveTestStore{}
						require.NoError(t, store.SaveLiveCall(context.Background(), record, time.Hour))
						service.accountRepo = &liveTestAccountRepo{account: account}
						service.cache = store
						service.liveAttestationCipher = cipher
						service.openaiWSPassthroughDialer = &liveTestDialer{conn: upstream}
					}
					resultCh := make(chan error, 1)
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						client, err := coderws.Accept(w, r, nil)
						if err != nil {
							resultCh <- err
							return
						}
						defer func() { _ = client.CloseNow() }()
						var proxyErr error
						if relay == "live" {
							proxyErr = service.ProxyLiveSideband(r.Context(), record, client, audit)
							service.finalizeLiveCall(record)
						} else {
							_, proxyErr = service.ProxyGrokRealtimeConn(r.Context(), nil, client, &GrokRealtimeUpstream{conn: upstream}, audit)
						}
						resultCh <- proxyErr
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
					require.NoError(t, client.Write(ctx, messageType, []byte(event.body)))
					_, _, err = client.Read(ctx)
					var clientClose coderws.CloseError
					require.ErrorAs(t, err, &clientClose)
					require.Equal(t, coderws.StatusPolicyViolation, clientClose.Code)
					select {
					case proxyErr := <-resultCh:
						var closeErr *OpenAIWSClientCloseError
						require.ErrorAs(t, proxyErr, &closeErr)
						require.Equal(t, coderws.StatusPolicyViolation, closeErr.StatusCode())
					case <-ctx.Done():
						t.Fatal("relay did not reject ambiguous event")
					}
					require.Zero(t, auditCalls.Load(), "ambiguous event types must be rejected before classification")
					select {
					case frame := <-upstream.writes:
						t.Fatalf("ambiguous event was forwarded upstream: %s", frame.payload)
					default:
					}
				})
			}
		}
	}
}
