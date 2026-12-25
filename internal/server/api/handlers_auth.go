package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"clipgear/internal/server/auth"
	"clipgear/internal/server/config"
	"clipgear/internal/server/repo"
	"clipgear/pkg/crypto"
	"clipgear/pkg/model"
	"clipgear/pkg/syncproto"
)

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req syncproto.RegisterRequest
	if !decodeJSONBody(w, r, defaultBodyLimitBytes, &req) {
		return
	}

	mode := s.RegistrationMode()
	if mode == config.RegistrationModeClosed {
		writeError(w, http.StatusForbidden, syncproto.ErrCodeRegistrationClosed, "new user registration is closed")
		return
	}

	username := strings.TrimSpace(req.Username)
	deviceID := strings.TrimSpace(req.DeviceID)
	if username == "" || len(username) > 64 || req.Password == "" || deviceID == "" || len(deviceID) > 128 {
		writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "username, password, and deviceId are required")
		return
	}

	nowMs := s.now().UnixMilli()
	inviteCode := strings.TrimSpace(req.InviteCode)
	if mode == config.RegistrationModeInviteCode {
		if inviteCode == "" {
			writeError(w, http.StatusBadRequest, syncproto.ErrCodeInvalidInviteCode, "invite code is required")
			return
		}
		// Pre-check invite code before Argon2id hashing so bogus codes cannot exhaust auth workers.
		inv, err := s.repo.GetInviteCode(r.Context(), inviteCode)
		if err != nil || inv.UsedCount >= inv.MaxUses || (inv.ExpiresAt != nil && *inv.ExpiresAt <= nowMs) {
			writeError(w, http.StatusBadRequest, syncproto.ErrCodeInvalidInviteCode, "invalid or expired invite code")
			return
		}
	}

	passwordHash, err := s.auth.HashPassword(r.Context(), req.Password)
	if err != nil {
		if errors.Is(err, auth.ErrBusy) {
			writeError(w, http.StatusServiceUnavailable, syncproto.ErrCodeAuthBusy, "authentication service is busy, please retry shortly")
			return
		}
		if errors.Is(err, auth.ErrEmptyPassword) {
			writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "password must not be empty")
			return
		}
		writeError(w, http.StatusInternalServerError, syncproto.ErrCodeInternal, "failed to hash password")
		return
	}

	rawRefresh, refreshHash, err := auth.GenerateRefreshToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, syncproto.ErrCodeInternal, "failed to generate refresh token")
		return
	}

	user, dev, err := s.repo.RegisterUser(r.Context(), repo.RegisterUserParams{
		Username:      username,
		PasswordHash:  passwordHash,
		QuotaBytes:    s.defaultUserQuotaBytes,
		ConsumeInvite: mode == config.RegistrationModeInviteCode,
		InviteCode:    inviteCode,
		Device: repo.UpsertDeviceParams{
			DeviceID:         deviceID,
			DeviceName:       strings.TrimSpace(req.DeviceName),
			Platform:         strings.TrimSpace(req.Platform),
			RefreshTokenHash: refreshHash,
			RefreshExpiresAt: s.auth.NextRefreshExpiryMilli(),
			LastIP:           extractClientIP(r),
			NowMs:            nowMs,
		},
		NowMs: nowMs,
	})
	if err != nil {
		switch {
		case errors.Is(err, repo.ErrInvalidInviteCode):
			writeError(w, http.StatusBadRequest, syncproto.ErrCodeInvalidInviteCode, "invalid or expired invite code")
		case errors.Is(err, repo.ErrUsernameTaken):
			writeError(w, http.StatusConflict, syncproto.ErrCodeUsernameTaken, "username is already taken")
		case errors.Is(err, repo.ErrInvalidInput):
			writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "invalid registration fields")
		default:
			writeError(w, http.StatusInternalServerError, syncproto.ErrCodeInternal, "failed to register user")
		}
		return
	}

	s.auth.DeviceCache().InvalidateDevice(user.ID, dev.DeviceID)

	accessToken, expiresAtMs, err := s.auth.IssueAccessToken(user.ID, dev.DeviceID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, syncproto.ErrCodeInternal, "failed to issue access token")
		return
	}

	writeJSON(w, http.StatusOK, syncproto.AuthResponse{
		UserID:       user.ID,
		Username:     user.Username,
		AccessToken:  accessToken,
		RefreshToken: rawRefresh,
		ExpiresAt:    expiresAtMs,
		QuotaBytes:   user.QuotaBytes,
		UsedBytes:    user.UsedBytes,
		Vault:        syncproto.VaultMetadata{Initialized: false, VaultEpoch: 0},
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req syncproto.LoginRequest
	if !decodeJSONBody(w, r, defaultBodyLimitBytes, &req) {
		return
	}

	username := strings.TrimSpace(req.Username)
	deviceID := strings.TrimSpace(req.DeviceID)
	if username == "" || req.Password == "" || deviceID == "" || len(deviceID) > 128 {
		writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "username, password, and deviceId are required")
		return
	}

	user, err := s.repo.GetUserByUsername(r.Context(), username)
	if err != nil {
		if errors.Is(err, repo.ErrUserNotFound) {
			writeError(w, http.StatusUnauthorized, syncproto.ErrCodeInvalidCredentials, "invalid username or password")
			return
		}
		writeError(w, http.StatusInternalServerError, syncproto.ErrCodeInternal, "failed to load user")
		return
	}

	if err := s.auth.VerifyPassword(r.Context(), req.Password, user.PasswordHash); err != nil {
		if errors.Is(err, auth.ErrBusy) {
			writeError(w, http.StatusServiceUnavailable, syncproto.ErrCodeAuthBusy, "authentication service is busy, please retry shortly")
			return
		}
		if errors.Is(err, auth.ErrPasswordMismatch) || errors.Is(err, auth.ErrInvalidPasswordHash) {
			writeError(w, http.StatusUnauthorized, syncproto.ErrCodeInvalidCredentials, "invalid username or password")
			return
		}
		writeError(w, http.StatusInternalServerError, syncproto.ErrCodeInternal, "failed to verify password")
		return
	}

	if user.IsDisabled {
		writeError(w, http.StatusForbidden, syncproto.ErrCodeUserDisabled, "user account is disabled")
		return
	}

	rawRefresh, refreshHash, err := auth.GenerateRefreshToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, syncproto.ErrCodeInternal, "failed to generate refresh token")
		return
	}

	nowMs := s.now().UnixMilli()
	dev, err := s.repo.UpsertDeviceSession(r.Context(), repo.UpsertDeviceParams{
		UserID:           user.ID,
		DeviceID:         deviceID,
		DeviceName:       strings.TrimSpace(req.DeviceName),
		Platform:         strings.TrimSpace(req.Platform),
		RefreshTokenHash: refreshHash,
		RefreshExpiresAt: s.auth.NextRefreshExpiryMilli(),
		LastIP:           extractClientIP(r),
		NowMs:            nowMs,
	})
	if err != nil {
		switch {
		case errors.Is(err, repo.ErrUserDisabled):
			writeError(w, http.StatusForbidden, syncproto.ErrCodeUserDisabled, "user account is disabled")
		case errors.Is(err, repo.ErrInvalidInput):
			writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "invalid device fields")
		default:
			writeError(w, http.StatusInternalServerError, syncproto.ErrCodeInternal, "failed to create device session")
		}
		return
	}

	// Clear any cached revoked status so a re-authenticated kicked device resumes immediately without waiting 30s TTL.
	s.auth.DeviceCache().InvalidateDevice(user.ID, dev.DeviceID)

	vault, err := s.repo.GetVault(r.Context(), user.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, syncproto.ErrCodeInternal, "failed to read vault metadata")
		return
	}

	accessToken, expiresAtMs, err := s.auth.IssueAccessToken(user.ID, dev.DeviceID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, syncproto.ErrCodeInternal, "failed to issue access token")
		return
	}

	writeJSON(w, http.StatusOK, syncproto.AuthResponse{
		UserID:       user.ID,
		Username:     user.Username,
		AccessToken:  accessToken,
		RefreshToken: rawRefresh,
		ExpiresAt:    expiresAtMs,
		QuotaBytes:   user.QuotaBytes,
		UsedBytes:    user.UsedBytes,
		Vault:        vault,
	})
}

func (s *Server) handleRefresh(w http.ResponseWriter, r *http.Request) {
	var req syncproto.RefreshRequest
	if !decodeJSONBody(w, r, defaultBodyLimitBytes, &req) {
		return
	}

	userID := strings.TrimSpace(req.UserID)
	deviceID := strings.TrimSpace(req.DeviceID)
	oldRaw := strings.TrimSpace(req.RefreshToken)
	if userID == "" || deviceID == "" || oldRaw == "" {
		writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "userId, deviceId, and refreshToken are required")
		return
	}

	newRaw, newHash, err := auth.GenerateRefreshToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, syncproto.ErrCodeInternal, "failed to generate refresh token")
		return
	}

	dev, err := s.repo.RotateRefreshToken(r.Context(), repo.RotateRefreshParams{
		UserID:       userID,
		DeviceID:     deviceID,
		OldTokenHash: auth.HashRefreshToken(oldRaw),
		NewTokenHash: newHash,
		NewExpiresAt: s.auth.NextRefreshExpiryMilli(),
		LastIP:       extractClientIP(r),
		NowMs:        s.now().UnixMilli(),
	})
	if err != nil {
		switch {
		case errors.Is(err, repo.ErrUserDisabled):
			writeError(w, http.StatusForbidden, syncproto.ErrCodeUserDisabled, "user account is disabled")
		case errors.Is(err, repo.ErrDeviceRevoked):
			writeError(w, http.StatusForbidden, syncproto.ErrCodeDeviceRevoked, "device session has been revoked")
		case errors.Is(err, repo.ErrInvalidRefreshToken), errors.Is(err, repo.ErrUserNotFound):
			writeError(w, http.StatusUnauthorized, syncproto.ErrCodeUnauthorized, "invalid or expired refresh token")
		case errors.Is(err, repo.ErrInvalidInput):
			writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "invalid refresh request")
		default:
			writeError(w, http.StatusInternalServerError, syncproto.ErrCodeInternal, "failed to rotate refresh token")
		}
		return
	}

	accessToken, expiresAtMs, err := s.auth.IssueAccessToken(dev.UserID, dev.DeviceID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, syncproto.ErrCodeInternal, "failed to issue access token")
		return
	}

	writeJSON(w, http.StatusOK, syncproto.RefreshResponse{
		AccessToken:  accessToken,
		RefreshToken: newRaw,
		ExpiresAt:    expiresAtMs,
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	sess := sessionFromContext(r.Context())
	if err := s.repo.RevokeDevice(r.Context(), sess.userID, sess.deviceID, s.now().UnixMilli()); err != nil && !errors.Is(err, repo.ErrDeviceNotFound) {
		writeError(w, http.StatusInternalServerError, syncproto.ErrCodeInternal, "failed to revoke session")
		return
	}
	s.auth.DeviceCache().InvalidateDevice(sess.userID, sess.deviceID)
	s.hub.DisconnectDevice(sess.userID, sess.deviceID, syncproto.WSFrameDeviceRevoked)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleListDevices(w http.ResponseWriter, r *http.Request) {
	sess := sessionFromContext(r.Context())
	devices, err := s.repo.ListActiveDevices(r.Context(), sess.userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, syncproto.ErrCodeInternal, "failed to list devices")
		return
	}
	out := make([]model.DeviceInfo, 0, len(devices))
	for _, d := range devices {
		out = append(out, model.DeviceInfo{
			DeviceID:   d.DeviceID,
			DeviceName: d.DeviceName,
			Platform:   d.Platform,
			LastSeenAt: d.LastSeenAt,
			IsCurrent:  d.DeviceID == sess.deviceID,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleRenameDevice(w http.ResponseWriter, r *http.Request) {
	sess := sessionFromContext(r.Context())
	targetDeviceID := strings.TrimSpace(r.PathValue("deviceId"))
	var req syncproto.RenameDeviceRequest
	if !decodeJSONBody(w, r, defaultBodyLimitBytes, &req) {
		return
	}
	newName := strings.TrimSpace(req.DeviceName)
	if targetDeviceID == "" || newName == "" || len(newName) > 128 {
		writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "valid deviceId and deviceName are required")
		return
	}

	if err := s.repo.RenameDevice(r.Context(), sess.userID, targetDeviceID, newName, s.now().UnixMilli()); err != nil {
		if errors.Is(err, repo.ErrDeviceNotFound) {
			writeError(w, http.StatusNotFound, syncproto.ErrCodeNotFound, "device not found")
			return
		}
		writeError(w, http.StatusInternalServerError, syncproto.ErrCodeInternal, "failed to rename device")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleRevokeDevice(w http.ResponseWriter, r *http.Request) {
	sess := sessionFromContext(r.Context())
	targetDeviceID := strings.TrimSpace(r.PathValue("deviceId"))
	if targetDeviceID == "" {
		writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "deviceId is required")
		return
	}
	if targetDeviceID == sess.deviceID {
		writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "cannot revoke current device; use /api/v1/auth/logout instead")
		return
	}

	if err := s.repo.RevokeDevice(r.Context(), sess.userID, targetDeviceID, s.now().UnixMilli()); err != nil {
		if errors.Is(err, repo.ErrDeviceNotFound) {
			writeError(w, http.StatusNotFound, syncproto.ErrCodeNotFound, "device not found")
			return
		}
		writeError(w, http.StatusInternalServerError, syncproto.ErrCodeInternal, "failed to revoke device")
		return
	}

	s.auth.DeviceCache().InvalidateDevice(sess.userID, targetDeviceID)
	s.hub.DisconnectDevice(sess.userID, targetDeviceID, syncproto.WSFrameDeviceRevoked)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleGetVault(w http.ResponseWriter, r *http.Request) {
	sess := sessionFromContext(r.Context())
	meta, err := s.repo.GetVault(r.Context(), sess.userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, syncproto.ErrCodeInternal, "failed to get vault metadata")
		return
	}
	writeJSON(w, http.StatusOK, meta)
}

func validateVaultParams(expectedEpoch, keyGen int, pubKey, salt []byte, kdfTime, kdfMemoryKB, kdfThreads int, wrappedVK, wrappedCK []byte) error {
	if expectedEpoch < 0 || keyGen < 0 {
		return crypto.ErrInvalidVaultParams
	}
	if err := crypto.ValidateKDFParams(salt, crypto.KDFParams{
		Time:     kdfTime,
		MemoryKB: kdfMemoryKB,
		Threads:  kdfThreads,
	}); err != nil {
		return err
	}
	if len(wrappedVK) != crypto.WrappedVaultKeyLen {
		return crypto.ErrInvalidVaultKey
	}
	if keyGen == 0 {
		if len(pubKey) != 0 || len(wrappedCK) != 0 {
			return crypto.ErrInvalidVaultParams
		}
		return nil
	}
	if err := crypto.ValidateX25519PublicKey(pubKey); err != nil {
		return err
	}
	if wrappedVK[0] != crypto.CipherVersionV2 {
		return crypto.ErrUnsupportedVersion
	}
	if len(wrappedCK) != 0 && (len(wrappedCK) != crypto.WrappedChainKeyLen || wrappedCK[0] != crypto.CipherVersionV2) {
		return crypto.ErrInvalidVaultKey
	}
	return nil
}

func (s *Server) handlePutVault(w http.ResponseWriter, r *http.Request) {
	sess := sessionFromContext(r.Context())
	var req syncproto.PutVaultRequest
	if !decodeJSONBody(w, r, defaultBodyLimitBytes, &req) {
		return
	}
	if err := validateVaultParams(req.ExpectedEpoch, req.KeyGen, req.VaultPubKey, req.VaultSalt, req.KDFTime, req.KDFMemoryKB, req.KDFThreads, req.WrappedVaultKey, req.WrappedChainKey); err != nil {
		writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, err.Error())
		return
	}

	meta, err := s.repo.PutVault(r.Context(), sess.userID, req, s.now().UnixMilli())
	if err != nil {
		var staleErr *repo.StaleKeyGenError
		switch {
		case errors.Is(err, repo.ErrVaultEpochMismatch):
			writeError(w, http.StatusConflict, syncproto.ErrCodeVaultEpochMismatch, "vault epoch mismatch")
		case errors.As(err, &staleErr):
			writeStaleKeyGenError(w, "vault ratchet key generation is stale", staleErr.CurrentKeyGen)
		case errors.Is(err, repo.ErrInvalidInput):
			writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, syncproto.ErrCodeInternal, "failed to save vault metadata")
		}
		return
	}
	writeJSON(w, http.StatusOK, meta)
}

func (s *Server) handleResetVault(w http.ResponseWriter, r *http.Request) {
	sess := sessionFromContext(r.Context())
	var req syncproto.ResetVaultRequest
	if !decodeJSONBody(w, r, defaultBodyLimitBytes, &req) {
		return
	}
	if err := validateVaultParams(req.ExpectedEpoch, req.KeyGen, req.VaultPubKey, req.VaultSalt, req.KDFTime, req.KDFMemoryKB, req.KDFThreads, req.WrappedVaultKey, req.WrappedChainKey); err != nil {
		writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, err.Error())
		return
	}

	res, err := s.repo.ResetVault(r.Context(), sess.userID, req, s.now().UnixMilli())
	if err != nil {
		switch {
		case errors.Is(err, repo.ErrVaultEpochMismatch):
			writeError(w, http.StatusConflict, syncproto.ErrCodeVaultEpochMismatch, "vault epoch mismatch")
		case errors.Is(err, repo.ErrInvalidInput):
			writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, syncproto.ErrCodeInternal, "failed to reset vault")
		}
		return
	}

	if len(res.DeletedS3Keys) > 0 {
		s.enqueueS3Delete(res.DeletedS3Keys)
	}
	s.hub.BroadcastVaultReset(sess.userID, res.Vault.VaultEpoch, sess.deviceID)
	writeJSON(w, http.StatusOK, res.Vault)
}

func (s *Server) handleGetRatchetHeaders(w http.ResponseWriter, r *http.Request) {
	sess := sessionFromContext(r.Context())
	epochStr := strings.TrimSpace(r.URL.Query().Get("vault_epoch"))
	vaultEpoch, err := strconv.Atoi(epochStr)
	if epochStr == "" || err != nil || vaultEpoch <= 0 {
		writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "valid vault_epoch query parameter is required")
		return
	}

	resp, err := s.repo.GetRatchetHeaders(r.Context(), sess.userID, vaultEpoch)
	if err != nil {
		switch {
		case errors.Is(err, repo.ErrVaultEpochMismatch):
			writeError(w, http.StatusConflict, syncproto.ErrCodeVaultEpochMismatch, "vault epoch mismatch")
		case errors.Is(err, repo.ErrInvalidInput):
			writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, syncproto.ErrCodeInternal, "failed to load ratchet headers")
		}
		return
	}
	if resp.Items == nil {
		resp.Items = []syncproto.RatchetEntityHeader{}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleRatchetVault(w http.ResponseWriter, r *http.Request) {
	sess := sessionFromContext(r.Context())
	var req syncproto.RatchetVaultRequest
	if !decodeJSONBody(w, r, pushBodyLimitBytes, &req) {
		return
	}
	if req.VaultEpoch <= 0 || req.ExpectedKeyGen < 1 || req.NewKeyGen != req.ExpectedKeyGen+1 {
		writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "invalid ratchet generation parameters")
		return
	}
	if len(req.WrappedChainKey) != crypto.WrappedChainKeyLen || req.WrappedChainKey[0] != crypto.CipherVersionV2 {
		writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "invalid wrappedChainKey")
		return
	}

	meta, err := s.repo.RatchetVault(r.Context(), sess.userID, req, s.now().UnixMilli())
	if err != nil {
		var staleErr *repo.StaleKeyGenError
		switch {
		case errors.Is(err, repo.ErrVaultEpochMismatch):
			writeError(w, http.StatusConflict, syncproto.ErrCodeVaultEpochMismatch, "vault epoch mismatch")
		case errors.As(err, &staleErr):
			writeStaleKeyGenError(w, "vault ratchet key generation is stale", staleErr.CurrentKeyGen)
		case errors.Is(err, repo.ErrRatchetConflict):
			writeError(w, http.StatusConflict, syncproto.ErrCodeRatchetConflict, "alive entity set changed concurrently during ratchet")
		case errors.Is(err, repo.ErrInvalidInput):
			writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, syncproto.ErrCodeInternal, "failed to ratchet vault")
		}
		return
	}

	s.hub.BroadcastVaultRatchet(sess.userID, meta.VaultEpoch, meta.KeyGen, sess.deviceID)
	writeJSON(w, http.StatusOK, meta)
}
