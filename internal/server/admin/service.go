package admin

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"clipgear/internal/server/auth"
	"clipgear/internal/server/config"
	"clipgear/internal/server/hub"
	"clipgear/internal/server/repo"
	"clipgear/pkg/syncproto"
)

const bytesPerMB int64 = 1024 * 1024

// Option 配置运维服务可选依赖。
type Option func(*Service)

// WithDeviceCache 注入在线服务端设备状态缓存（同进程禁用账号时立即失效缓存）。
func WithDeviceCache(c *auth.DeviceStatusCache) Option {
	return func(s *Service) {
		if c != nil {
			s.cache = c
		}
	}
}

// WithHub 注入 WebSocket 广播中心（同进程禁用账号时立即断开连接）。
func WithHub(h *hub.Hub) Option {
	return func(s *Service) {
		if h != nil {
			s.hub = h
		}
	}
}

// WithClock 注入自定义时钟函数。
func WithClock(nowFn func() time.Time) Option {
	return func(s *Service) {
		if nowFn != nil {
			s.now = nowFn
		}
	}
}

// CreateInviteParams 为创建邀请码的参数。
type CreateInviteParams struct {
	Code      string
	MaxUses   int
	ExpiresIn time.Duration
}

// Service 封装同步服务端账号、存储配额与邀请码的运维操作。
type Service struct {
	repo              repo.Repository
	hasher            *auth.PasswordHasher
	defaultQuotaBytes int64
	cache             *auth.DeviceStatusCache
	hub               *hub.Hub
	now               func() time.Time
}

// NewService 创建运维管理服务实例。
func NewService(r repo.Repository, hasher *auth.PasswordHasher, defaultQuotaBytes int64, opts ...Option) *Service {
	if hasher == nil {
		hasher = auth.NewPasswordHasher()
	}
	if defaultQuotaBytes <= 0 {
		defaultQuotaBytes = config.DefaultUserQuotaMB * bytesPerMB
	}
	s := &Service{
		repo:              r,
		hasher:            hasher,
		defaultQuotaBytes: defaultQuotaBytes,
		now:               time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// CreateInviteCode 生成或按指定字符串创建邀请码。
func (s *Service) CreateInviteCode(ctx context.Context, p CreateInviteParams) (*repo.InviteCode, error) {
	maxUses := p.MaxUses
	if maxUses <= 0 {
		maxUses = 1
	}
	code := strings.TrimSpace(p.Code)
	if code == "" {
		generated, err := generateReadableInviteCode()
		if err != nil {
			return nil, err
		}
		code = generated
	}

	nowMs := s.now().UnixMilli()
	var expiresAt *int64
	if p.ExpiresIn > 0 {
		exp := nowMs + p.ExpiresIn.Milliseconds()
		expiresAt = &exp
	}

	inv := repo.InviteCode{
		Code:      code,
		MaxUses:   maxUses,
		UsedCount: 0,
		ExpiresAt: expiresAt,
		CreatedAt: nowMs,
	}
	if err := s.repo.CreateInviteCode(ctx, inv); err != nil {
		return nil, err
	}
	return &inv, nil
}

// ListInviteCodes 列出全部邀请码记录。
func (s *Service) ListInviteCodes(ctx context.Context) ([]repo.InviteCode, error) {
	return s.repo.ListInviteCodes(ctx)
}

// CreateUser 创建新用户账号（quotaMB <= 0 时使用服务端默认存储配额）。
func (s *Service) CreateUser(ctx context.Context, username, password string, quotaMB int64) (*repo.User, error) {
	trimmedUser := strings.TrimSpace(username)
	if trimmedUser == "" {
		return nil, errors.New("username is required")
	}
	if password == "" {
		return nil, errors.New("password is required")
	}

	quotaBytes := s.defaultQuotaBytes
	if quotaMB > 0 {
		quotaBytes = quotaMB * bytesPerMB
	}

	hash, err := s.hasher.HashPassword(ctx, password)
	if err != nil {
		return nil, err
	}

	return s.repo.CreateUser(ctx, repo.CreateUserParams{
		Username:     trimmedUser,
		PasswordHash: hash,
		QuotaBytes:   quotaBytes,
		NowMs:        s.now().UnixMilli(),
	})
}

// ListUsers 列出全部注册用户及配额占用。
func (s *Service) ListUsers(ctx context.Context) ([]repo.User, error) {
	return s.repo.ListUsers(ctx)
}

// ResolveUser 支持按用户名或用户 UUID 查询目标账号。
func (s *Service) ResolveUser(ctx context.Context, identifier string) (*repo.User, error) {
	trimmed := strings.TrimSpace(identifier)
	if trimmed == "" {
		return nil, repo.ErrUserNotFound
	}
	if _, err := uuid.Parse(trimmed); err == nil {
		if u, byIDErr := s.repo.GetUserByID(ctx, trimmed); byIDErr == nil {
			return u, nil
		}
	}
	return s.repo.GetUserByUsername(ctx, trimmed)
}

// SetUserQuotaMB 按 MB 调整指定用户的存储配额。
func (s *Service) SetUserQuotaMB(ctx context.Context, identifier string, quotaMB int64) (*repo.User, error) {
	if quotaMB <= 0 {
		return nil, errors.New("quota-mb must be a positive integer")
	}
	u, err := s.ResolveUser(ctx, identifier)
	if err != nil {
		return nil, err
	}
	return s.repo.SetUserQuota(ctx, u.ID, quotaMB*bytesPerMB, s.now().UnixMilli())
}

// SetUserDisabled 禁用或重新启用指定用户账号。
func (s *Service) SetUserDisabled(ctx context.Context, identifier string, disabled bool) (*repo.User, error) {
	u, err := s.ResolveUser(ctx, identifier)
	if err != nil {
		return nil, err
	}
	updated, err := s.repo.SetUserDisabled(ctx, u.ID, disabled, s.now().UnixMilli())
	if err != nil {
		return nil, err
	}
	if s.cache != nil {
		s.cache.InvalidateUser(updated.ID)
	}
	if disabled && s.hub != nil {
		s.hub.DisconnectUser(updated.ID, syncproto.WSFrameDeviceRevoked)
	}
	return updated, nil
}

func generateReadableInviteCode() (string, error) {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate invite code randomness: %w", err)
	}
	var b strings.Builder
	b.Grow(17)
	b.WriteString("CG-")
	for i, v := range raw {
		if i > 0 && i%4 == 0 {
			b.WriteByte('-')
		}
		b.WriteByte(alphabet[int(v)%len(alphabet)])
	}
	return b.String(), nil
}
