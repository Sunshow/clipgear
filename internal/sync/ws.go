package sync

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"

	"clipgear/internal/platform"
	"clipgear/pkg/syncproto"
)

const (
	defaultWSBaseBackoff = 1 * time.Second
	defaultWSMaxBackoff  = 60 * time.Second
	wsDialTimeout        = 12 * time.Second
	wsMaxInboundBytes    = 16 * 1024
)

func buildWSURL(serverURL string) string {
	norm := platform.NormalizeServerURL(serverURL)
	switch {
	case strings.HasPrefix(norm, "https://"):
		return "wss://" + strings.TrimPrefix(norm, "https://") + "/api/v1/sync/ws"
	case strings.HasPrefix(norm, "http://"):
		return "ws://" + strings.TrimPrefix(norm, "http://") + "/api/v1/sync/ws"
	case strings.HasPrefix(norm, "wss://"), strings.HasPrefix(norm, "ws://"):
		return norm + "/api/v1/sync/ws"
	default:
		return "ws://" + norm + "/api/v1/sync/ws"
	}
}

func computeJitteredBackoff(base, maxDur time.Duration, attempt int) time.Duration {
	if base <= 0 {
		base = defaultWSBaseBackoff
	}
	if maxDur < base {
		maxDur = defaultWSMaxBackoff
	}
	shift := attempt
	if shift < 0 {
		shift = 0
	}
	if shift > 10 {
		shift = 10
	}
	d := base << shift
	if d <= 0 || d > maxDur {
		d = maxDur
	}

	// [0.8x, 1.2x] 抖动避免多设备网络恢复瞬间惊群重连
	var rnd [2]byte
	_, _ = rand.Read(rnd[:])
	factorPermille := 800 + int64(binary.LittleEndian.Uint16(rnd[:])%401)
	jittered := time.Duration(int64(d) * factorPermille / 1000)
	if jittered > maxDur {
		jittered = maxDur
	}
	if jittered <= 0 {
		jittered = base
	}
	return jittered
}

func dialWSOnce(ctx context.Context, httpClient *http.Client, wsURL, bearerToken string) (*websocket.Conn, int, syncproto.ErrorResponse, error) {
	dialCtx, cancel := context.WithTimeout(ctx, wsDialTimeout)
	defer cancel()

	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+bearerToken)

	conn, resp, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{
		HTTPClient: httpClient,
		HTTPHeader: hdr,
	})
	if err == nil {
		return conn, http.StatusSwitchingProtocols, syncproto.ErrorResponse{}, nil
	}

	status := 0
	var errDto syncproto.ErrorResponse
	if resp != nil {
		status = resp.StatusCode
		if resp.Body != nil {
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			_ = json.Unmarshal(raw, &errDto)
			if strings.TrimSpace(errDto.Message) == "" && len(raw) > 0 {
				errDto.Message = summarizeAPIErrorMessage(status, "", raw)
			}
		}
	}
	return nil, status, errDto, humanizeSyncTransportError(err)
}

func (e *Engine) runWSLoop(wsCtx context.Context, gen uint64, serverURL string) {
	wsURL := buildWSURL(serverURL)
	attempt := 0
	connectedEver := false

	for {
		if wsCtx.Err() != nil || e.currentGen() != gen {
			return
		}

		tok, tokErr := e.client.getValidAccessToken(wsCtx, gen)
		if tokErr != nil {
			if wsCtx.Err() != nil || e.currentGen() != gen {
				return
			}
			if isAuthFatalError(tokErr) {
				e.handleAuthExpired(gen, tokErr.Error())
				return
			}
			e.onWSDisconnected(gen, tokErr)
			if !e.sleepWSBackoff(wsCtx, computeJitteredBackoff(e.wsBaseBackoff, e.wsMaxBackoff, attempt)) {
				return
			}
			attempt++
			continue
		}

		conn, status, errDto, dialErr := dialWSOnce(wsCtx, e.client.HTTPClient(), wsURL, tok)
		if dialErr != nil {
			if wsCtx.Err() != nil || e.currentGen() != gen {
				return
			}
			if status == http.StatusForbidden || errDto.Code == syncproto.ErrCodeDeviceRevoked || errDto.Code == syncproto.ErrCodeUserDisabled {
				msg := errDto.Message
				if msg == "" {
					msg = "device session has been revoked"
				}
				e.handleAuthExpired(gen, msg)
				return
			}
			if status == http.StatusUnauthorized {
				newTok, refErr := e.client.ensureFreshAccessToken(wsCtx, gen, tok)
				if refErr != nil {
					if wsCtx.Err() != nil || e.currentGen() != gen {
						return
					}
					if isAuthFatalError(refErr) {
						e.handleAuthExpired(gen, refErr.Error())
						return
					}
					e.onWSDisconnected(gen, refErr)
					if !e.sleepWSBackoff(wsCtx, computeJitteredBackoff(e.wsBaseBackoff, e.wsMaxBackoff, attempt)) {
						return
					}
					attempt++
					continue
				}
				conn, status, errDto, dialErr = dialWSOnce(wsCtx, e.client.HTTPClient(), wsURL, newTok)
				if dialErr != nil {
					if wsCtx.Err() != nil || e.currentGen() != gen {
						return
					}
					if status == http.StatusUnauthorized || status == http.StatusForbidden ||
						errDto.Code == syncproto.ErrCodeDeviceRevoked || errDto.Code == syncproto.ErrCodeUserDisabled {
						msg := errDto.Message
						if msg == "" {
							msg = "authentication expired"
						}
						e.handleAuthExpired(gen, msg)
						return
					}
					e.onWSDisconnected(gen, dialErr)
					if !e.sleepWSBackoff(wsCtx, computeJitteredBackoff(e.wsBaseBackoff, e.wsMaxBackoff, attempt)) {
						return
					}
					attempt++
					continue
				}
			} else {
				e.onWSDisconnected(gen, dialErr)
				if !e.sleepWSBackoff(wsCtx, computeJitteredBackoff(e.wsBaseBackoff, e.wsMaxBackoff, attempt)) {
					return
				}
				attempt++
				continue
			}
		}

		conn.SetReadLimit(wsMaxInboundBytes)
		attempt = 0
		isReconnect := connectedEver
		connectedEver = true
		e.onWSConnected(gen, isReconnect)

		if shouldStop := e.readWSConn(wsCtx, gen, conn); shouldStop {
			return
		}
	}
}

func (e *Engine) readWSConn(wsCtx context.Context, gen uint64, conn *websocket.Conn) (stopForever bool) {
	defer func() {
		_ = conn.CloseNow()
	}()

	for {
		_, data, err := conn.Read(wsCtx)
		if err != nil {
			if wsCtx.Err() != nil || e.currentGen() != gen {
				return true
			}
			var closeErr websocket.CloseError
			if errors.As(err, &closeErr) {
				if closeErr.Code == websocket.StatusPolicyViolation ||
					closeErr.Reason == syncproto.WSFrameDeviceRevoked ||
					closeErr.Reason == "user_disabled" {
					reason := closeErr.Reason
					if reason == "" {
						reason = "device session has been revoked"
					}
					e.handleAuthExpired(gen, reason)
					return true
				}
			}
			e.onWSDisconnected(gen, err)
			return false
		}

		var frame syncproto.WSControlFrame
		if json.Unmarshal(data, &frame) != nil {
			continue
		}

		switch frame.Type {
		case syncproto.WSFramePoke:
			e.onWSPoke(gen, frame.LatestSeq, frame.FromDeviceID)

		case syncproto.WSFrameVaultReset:
			_ = conn.Close(websocket.StatusNormalClosure, "vault_reset")
			e.onWSVaultReset(gen, frame.VaultEpoch)
			return true

		case syncproto.WSFrameVaultRatchet:
			e.onWSVaultRatchet(gen, frame.VaultEpoch, frame.KeyGen)

		case syncproto.WSFrameDeviceRevoked:
			_ = conn.CloseNow()
			e.handleAuthExpired(gen, "device session has been revoked")
			return true
		}
	}
}

func (e *Engine) sleepWSBackoff(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-e.wsWakeBackoffCh:
		return ctx.Err() == nil
	case <-timer.C:
		return true
	}
}
