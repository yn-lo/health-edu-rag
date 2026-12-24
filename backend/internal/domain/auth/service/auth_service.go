package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"time"
	"unicode"

	"github.com/redis/go-redis/v9"

	"health-edu-rag/internal/config"
	"health-edu-rag/internal/domain/auth/entity"
	"health-edu-rag/internal/platform/crypto"
	"health-edu-rag/internal/platform/postgres"
	"health-edu-rag/internal/shared/constants"
	"health-edu-rag/internal/shared/contextkeys"
	apperrors "health-edu-rag/internal/shared/errors"
	"health-edu-rag/internal/shared/identity"
)

// 用户名与密码约束。
const (
	passwordMinLen         = 8
	usernameMinLen         = 3
	usernameMaxLen         = 64
	phoneMaxLen            = 20
	emergencyContactMaxLen = 64
	emergencyPhoneMaxLen   = 20
)

// blacklistKeyPrefix logout 写入 Redis 的 refresh token 黑名单 key 前缀。
const blacklistKeyPrefix = "blacklist:refresh:"

// passwordResetKeyPrefix 密码重置 token 在 Redis 中的 key 前缀。
// value 为 user_id 字符串，TTL 由 passwordResetTTL 控制。
const passwordResetKeyPrefix = "password_reset:"

// passwordResetTTL 密码重置 token 有效期（15 分钟）。
const passwordResetTTL = 15 * time.Minute

// UserRepo 定义 AuthService 所需的用户数据访问能力（消费者接口）。
// 实现在 internal/domain/auth/repository 包，由 di 装配时注入。
type UserRepo interface {
	GetByUsername(ctx context.Context, username string) (*entity.User, error)
	GetByID(ctx context.Context, id int64) (*entity.User, error)
	GetByIDIncludeDeleted(ctx context.Context, id int64) (*entity.User, error)
	Create(ctx context.Context, username, passwordHash, role string) (*entity.User, error)
	CreateWithPrimaryDept(ctx context.Context, username, passwordHash, role string, deptID int64) (*entity.User, error)
	UpdatePrimaryDept(ctx context.Context, userID, deptID int64) error
	UpdatePasswordHash(ctx context.Context, userID int64, passwordHash string) error
	UpdateProfile(ctx context.Context, userID int64, phone string, dateOfBirth *time.Time,
		gender, emergencyContact, emergencyPhone string) error
	SetActive(ctx context.Context, userID int64, active bool) error
	SoftDelete(ctx context.Context, userID int64) error
	Restore(ctx context.Context, userID int64) error
	UpdateRole(ctx context.Context, userID int64, role string) error
	List(ctx context.Context, memberDeptID *int64, limit, offset int,
		filter entity.AccountFilter) ([]*entity.User, int64, error)
}

// InviteRepo 定义 AuthService 所需的邀请码数据访问能力（消费者接口，ISP）。
// 实现在 internal/domain/auth/repository 包，由 di 装配时注入。
type InviteRepo interface {
	Create(ctx context.Context, ic *entity.InviteCode) error
	List(ctx context.Context, limit, offset int) ([]*entity.InviteCode, int64, error)
	ConsumeForRegistration(ctx context.Context, code, username, passwordHash, role string) (*entity.User, error)
}

// LoginResponse 统一登录响应体。
type LoginResponse struct {
	Access  string   `json:"access"`
	Refresh string   `json:"refresh"`
	User    UserInfo `json:"user"`
}

// UserInfo 统一登录响应中的用户信息。
type UserInfo struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Role     string `json:"role"`
	DeptID   int64  `json:"dept_id"`
}

// RegisterResponse 患者注册响应体。
type RegisterResponse struct {
	Access  string           `json:"access"`
	Refresh string           `json:"refresh"`
	User    RegisterUserInfo `json:"user"`
}

// RegisterUserInfo 注册响应中的用户信息。
type RegisterUserInfo struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Role     string `json:"role"`
}

// ProfileDTO 已登录用户的个人资料（GET/PATCH /api/auth/profile）。
type ProfileDTO struct {
	ID               int64      `json:"id"`
	Username         string     `json:"username"`
	Role             string     `json:"role"`
	Phone            string     `json:"phone"`
	DateOfBirth      *time.Time `json:"date_of_birth"`
	Gender           string     `json:"gender"`
	EmergencyContact string     `json:"emergency_contact"`
	EmergencyPhone   string     `json:"emergency_phone"`
	DeptID           int64      `json:"dept_id"`
}

// AccountDTO 管理员视角的账户信息（账户管理端点）。
// 不含 password_hash--敏感字段绝不出 service 层。
type AccountDTO struct {
	ID               int64      `json:"id"`
	Username         string     `json:"username"`
	Role             string     `json:"role"`
	Phone            string     `json:"phone"`
	DateOfBirth      *time.Time `json:"date_of_birth"`
	Gender           string     `json:"gender"`
	EmergencyContact string     `json:"emergency_contact"`
	EmergencyPhone   string     `json:"emergency_phone"`
	PrimaryDeptID    int64      `json:"primary_dept_id"`
	PrimaryDeptName  string     `json:"primary_dept_name"`
	IsActive         bool       `json:"is_active"`
	IsDeleted        bool       `json:"is_deleted"`
	CreatedAt        time.Time  `json:"created_at"`
}

// RedisClient 定义 AuthService 所需的 Redis 操作（消费者接口）。
// *redis.Client 隐式满足此接口，由 di 装配时注入。
type RedisClient interface {
	Set(ctx context.Context, key string, value any, expiration time.Duration) *redis.StatusCmd
	Get(ctx context.Context, key string) *redis.StringCmd
	SetNX(ctx context.Context, key string, value any, expiration time.Duration) *redis.BoolCmd
	Del(ctx context.Context, keys ...string) *redis.IntCmd
}

// TokenParser 校验 token 并返回声明（消费者定义，ISP）。*middleware.Authenticator 实现此接口。
type TokenParser interface {
	Parse(tokenString string) (*identity.Claims, error)
}

// AuthService 实现登录/注册/刷新/登出/密码重置业务逻辑。
type AuthService struct {
	repo   UserRepo
	invite InviteRepo
	issuer *TokenIssuer
	auth   TokenParser
	rdb    RedisClient
	cfg    *config.Config
}

// NewAuthService 构造 AuthService。
func NewAuthService(
	repo UserRepo,
	invite InviteRepo,
	issuer *TokenIssuer,
	auth TokenParser,
	rdb RedisClient,
	cfg *config.Config,
) *AuthService {
	return &AuthService{repo: repo, invite: invite, issuer: issuer, auth: auth, rdb: rdb, cfg: cfg}
}

// UnifiedLogin 统一登录。不校验角色，登录后由前端根据 user.role 跳转对应端。
func (s *AuthService) UnifiedLogin(ctx context.Context, username, password string) (*LoginResponse, error) {
	u, access, refresh, err := s.login(ctx, username, password, false, true)
	if err != nil {
		return nil, err
	}
	return &LoginResponse{
		Access:  access,
		Refresh: refresh,
		User:    UserInfo{ID: u.ID, Username: u.Username, Role: u.Role, DeptID: u.PrimaryDeptID},
	}, nil
}

// login 共用登录校验与 token 签发逻辑。skipRoleCheck=true 跳过角色校验（统一登录）。
// 返回 (user, access, refresh, err)，由 UnifiedLogin 包装为响应 DTO。
// 关键路径均记录业务日志（conventions.md §3）：PII 保护--不记录 username 明文，仅 user_id/role。
func (s *AuthService) login(
	ctx context.Context, username, password string, requireStaff bool, skipRoleCheck bool,
) (u *entity.User, access, refresh string, err error) {
	endpoint := "patient"
	if requireStaff {
		endpoint = "staff"
	}
	if skipRoleCheck {
		endpoint = "unified"
	}
	u, err = s.repo.GetByUsername(ctx, username)
	if err != nil {
		return nil, "", "", fmt.Errorf("get user: %w", err)
	}
	// 用户不存在与密码错误统一返回 401，避免泄露用户是否存在；日志不记 username。
	if u == nil {
		slog.WarnContext(ctx, "login failed: user not found", "endpoint", endpoint)
		return nil, "", "", apperrors.Unauthorized("AUTH_INVALID_CREDENTIALS", "用户名或密码错误")
	}
	if u.IsLocked() {
		slog.WarnContext(ctx, "login blocked: account locked", "user_id", u.ID)
		return nil, "", "", apperrors.Locked("AUTH_ACCOUNT_LOCKED", "账户已锁定，请联系管理员")
	}
	if err := crypto.ComparePasswordAndPassword(u.PasswordHash, password); err != nil {
		slog.WarnContext(ctx, "login failed: invalid credentials", "user_id", u.ID)
		return nil, "", "", apperrors.Unauthorized("AUTH_INVALID_CREDENTIALS", "用户名或密码错误")
	}
	if !skipRoleCheck {
		if requireStaff {
			if !constants.IsStaff(u.Role) {
				slog.WarnContext(ctx, "cross-end login denied", "user_id", u.ID, "role", u.Role, "endpoint", "staff")
				return nil, "", "", apperrors.Forbidden("AUTH_NOT_STAFF", "非医护角色禁止访问医护端")
			}
		} else {
			if u.Role != constants.RolePatient {
				slog.WarnContext(ctx, "cross-end login denied", "user_id", u.ID, "role", u.Role, "endpoint", "patient")
				return nil, "", "", apperrors.Forbidden("AUTH_NOT_PATIENT", "非患者角色禁止访问患者端")
			}
		}
	}
	access, refresh, err = s.issuer.Issue(ctx, u.ID, u.Role, u.PrimaryDeptID, u.TokenVersion)
	if err != nil {
		return nil, "", "", fmt.Errorf("issue token: %w", err)
	}
	slog.InfoContext(ctx, "login success", "user_id", u.ID, "role", u.Role)
	return u, access, refresh, nil
}

// Register 患者注册。必须持有效邀请码（一次性、未过期、角色 PATIENT）。
// 事务内校验并消费邀请码 + 创建用户，随后签发 token。角色固定为 PATIENT。
func (s *AuthService) Register(ctx context.Context, username, password, inviteCode string) (*RegisterResponse, error) {
	if err := validateUsername(username); err != nil {
		return nil, err
	}
	if err := validatePasswordStrength(password); err != nil {
		return nil, err
	}
	if inviteCode == "" {
		return nil, apperrors.Validation("VALIDATION_MISSING", "邀请码必填")
	}
	hash, err := crypto.HashPassword(password, s.cfg.Argon2)
	if err != nil {
		return nil, fmt.Errorf("hash password: %w", err)
	}
	u, err := s.invite.ConsumeForRegistration(ctx, inviteCode, username, hash, constants.RolePatient)
	if err != nil {
		if errors.Is(err, entity.ErrInviteInvalid) {
			// 统一消息：不区分码不存在/过期/已用，避免探测有效码。
			return nil, apperrors.Validation("AUTH_INVALID_INVITE", "邀请码无效或已过期")
		}
		if postgres.IsUniqueViolation(err) {
			return nil, apperrors.Conflict("AUTH_USERNAME_EXISTS", "用户名已存在")
		}
		return nil, fmt.Errorf("register with invite: %w", err)
	}
	access, refresh, err := s.issuer.Issue(ctx, u.ID, u.Role, 0, 0)
	if err != nil {
		return nil, fmt.Errorf("issue token: %w", err)
	}
	return &RegisterResponse{
		Access:  access,
		Refresh: refresh,
		User:    RegisterUserInfo{ID: u.ID, Username: u.Username, Role: u.Role},
	}, nil
}

// 邀请码有效期（30 天）。
const inviteCodeTTL = 30 * 24 * time.Hour

// 生成数量上下限。
const (
	defaultInviteCount = 1
	maxInviteCount     = 100
)

// InviteCodeDTO 管理员视角的邀请码信息。
type InviteCodeDTO struct {
	ID        int64      `json:"id"`
	Code      string     `json:"code"`
	Role      string     `json:"role"`
	CreatedBy int64      `json:"created_by"`
	UsedBy    *int64     `json:"used_by"`
	UsedAt    *time.Time `json:"used_at"`
	ExpiresAt time.Time  `json:"expires_at"`
	CreatedAt time.Time  `json:"created_at"`
}

// CreateInviteCodes 管理员生成患者邀请码（仅管理员，router 层 RequireAdmin 已约束，此处双保险）。
// count 为生成数量，越界时收口到 [1, maxInviteCount]。每个码均为 6 位纯数字、有效期 30 天、一次性。
// 生成时对 DB 唯一约束冲突自动重试，保证返回的每个码都唯一且已落库。
func (s *AuthService) CreateInviteCodes(
	ctx context.Context, actorID int64, actorRole string, count int,
) ([]InviteCodeDTO, error) {
	if !constants.IsAdmin(actorRole) {
		return nil, apperrors.Forbidden("AUTH_NOT_ADMIN", "仅管理员可生成邀请码")
	}
	if count <= 0 {
		count = defaultInviteCount
	}
	if count > maxInviteCount {
		count = maxInviteCount
	}
	expiresAt := time.Now().Add(inviteCodeTTL)
	dtos := make([]InviteCodeDTO, 0, count)
	for len(dtos) < count {
		ic := &entity.InviteCode{
			Code:      generateInviteCode(),
			Role:      constants.RolePatient,
			CreatedBy: actorID,
			ExpiresAt: expiresAt,
		}
		if err := s.invite.Create(ctx, ic); err != nil {
			if postgres.IsUniqueViolation(err) {
				continue // 撞码，重新生成
			}
			return nil, fmt.Errorf("create invite code: %w", err)
		}
		dtos = append(dtos, InviteCodeDTO{
			ID: ic.ID, Code: ic.Code, Role: ic.Role, CreatedBy: ic.CreatedBy,
			UsedBy: ic.UsedBy, UsedAt: ic.UsedAt, ExpiresAt: ic.ExpiresAt, CreatedAt: ic.CreatedAt,
		})
	}
	return dtos, nil
}

// ListInviteCodes 管理员分页查询邀请码（含已用/已过期，创建倒序）。
func (s *AuthService) ListInviteCodes(
	ctx context.Context, actorRole string, limit, offset int,
) ([]InviteCodeDTO, int64, error) {
	if !constants.IsAdmin(actorRole) {
		return nil, 0, apperrors.Forbidden("AUTH_NOT_ADMIN", "仅管理员可查看邀请码")
	}
	codes, total, err := s.invite.List(ctx, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list invite codes: %w", err)
	}
	dtos := make([]InviteCodeDTO, 0, len(codes))
	for _, c := range codes {
		dtos = append(dtos, InviteCodeDTO{
			ID: c.ID, Code: c.Code, Role: c.Role, CreatedBy: c.CreatedBy,
			UsedBy: c.UsedBy, UsedAt: c.UsedAt, ExpiresAt: c.ExpiresAt, CreatedAt: c.CreatedAt,
		})
	}
	return dtos, total, nil
}

// inviteCodeDigits 邀请码字符集（仅数字）。
const inviteCodeDigits = "0123456789"

// generateInviteCode 生成 N 位纯数字邀请码（crypto/rand 安全随机）。
func generateInviteCode() string {
	const n = 6
	b := make([]byte, n)
	// rand.Read 极难失败；失败时返回固定长度但可能非随机的值，交由唯一约束兜底重试。
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = inviteCodeDigits[int(b[i])%len(inviteCodeDigits)]
	}
	return string(b[:n])
}

// Refresh 校验 refresh token 签名、类型，原子占用后签发新的 access+refresh（轮换）。
// 轮换：用 SETNX 原子占用旧 refresh token，消除"检查->签发->黑名单"之间的竞态窗口。
// 重新从 DB 加载用户--不信任 token 中的 role/dept/is_active，防止用户被降级/锁定后仍凭旧 token 获取高权限。
//
// 顺序：Parse 验签 -> token_type 校验 -> DB 重载用户 + 锁定校验 -> SETNX 原子占用 -> 签发新 token。
// DB 校验前移到 tryClaim 之前--避免 DB 故障时 token 已被 SETNX 消费但无法签发新 token，
// 导致用户被迫重新登录（R6-4 修复：原顺序 tryClaim 在 GetByID 之前，DB 抖动即丢 token）。
//
// ponytail: fail-closed 设计--DB 与 Redis 同时故障时用户无法刷新，这是安全优先于可用性的设计选择，折中。
// 上限：依赖双重可用性（DB + Redis）才能刷新；升级路径：Redis 故障时可降级为"DB 单点校验 + 写入延迟黑名单"，
// 但会重新引入 TOCTOU 竞态，目前不做（运维侧需保证 Redis 高可用）。
func (s *AuthService) Refresh(ctx context.Context, refreshToken string) (access, refresh string, err error) {
	claims, err := s.auth.Parse(refreshToken)
	if err != nil {
		return "", "", apperrors.Unauthorized("AUTH_INVALID_REFRESH", "无效的 refresh token")
	}
	if claims.TokenType != TokenTypeRefresh {
		return "", "", apperrors.Unauthorized("AUTH_INVALID_REFRESH", "token 类型错误")
	}
	// 先重新加载用户：校验账户仍然存在、未锁定、角色/科室为最新值。
	// 放在 tryClaim 之前--DB 故障时不会消费 refresh token，用户可重试而非被迫重新登录。
	u, err := s.repo.GetByID(ctx, claims.UserID)
	if err != nil {
		return "", "", fmt.Errorf("reload user: %w", err)
	}
	if u == nil {
		return "", "", apperrors.Unauthorized("AUTH_INVALID_REFRESH", "用户不存在")
	}
	if u.IsLocked() {
		return "", "", apperrors.Locked("AUTH_ACCOUNT_LOCKED", "账户已锁定，请联系管理员")
	}
	// 会话版本校验：密码变更后 token_version 递增，旧 refresh token 一并失效，
	// 防止被盗 refresh token 在改密后继续轮换换取新令牌（P1）。
	if claims.TokenVersion != u.TokenVersion {
		return "", "", apperrors.Unauthorized("AUTH_INVALID_REFRESH", "refresh token 已失效")
	}
	// 原子占用旧 token：SETNX 消除 isBlacklisted+blacklist 之间的 TOCTOU 竞态。
	// 并发 Refresh 携带同一 token 时，仅首个 SETNX 成功，其余直接拒绝--防止 token 复制。
	// fail-closed：Redis 故障时拒绝刷新，用户需重新登录（UnifiedLogin 仅依赖 PostgreSQL）。
	//   安全优先于可用性--Redis 不可用正是攻击者最可能利用 token 复制的窗口。
	claimed, err := s.tryClaim(ctx, refreshToken)
	if err != nil {
		slog.ErrorContext(ctx, "claim refresh token failed, refresh denied", "err", err)
		return "", "", apperrors.ServiceUnavailable("AUTH_REFRESH_UNAVAILABLE", "刷新服务暂不可用，请稍后重试或重新登录")
	}
	if !claimed {
		return "", "", apperrors.Unauthorized("AUTH_INVALID_REFRESH", "refresh token 已失效")
	}
	access, refresh, err = s.issuer.Issue(ctx, u.ID, u.Role, u.PrimaryDeptID, u.TokenVersion)
	if err != nil {
		return "", "", fmt.Errorf("issue token: %w", err)
	}
	// 旧 refresh token 已由 tryClaim 原子占用（SETNX），无需再次 blacklist。
	return access, refresh, nil
}

// Logout 将 refresh token 加入 Redis 黑名单，TTL = refresh token TTL。
// 已失效（已登出 / 已轮换）的 refresh token 再调用 logout 返回 401（spec T-AUTH-10）。
//
// 校验链：签名 -> token_type=refresh -> user_id 与 access token 一致 -> tryClaim 原子占用。
// 用 tryClaim 而非 blacklist：SETNX 失败表示已被占用（先前 logout 或 refresh 轮换），
// 此时返回 401 与规范一致，避免重复登出被静默忽略而前端无法识别 token 失效。
// user_id 一致性校验防止跨用户登出 DoS（攻击者用自己 access token + 他人 refresh token）。
func (s *AuthService) Logout(ctx context.Context, refreshToken string) error {
	claims, err := s.auth.Parse(refreshToken)
	if err != nil {
		return apperrors.Unauthorized("AUTH_INVALID_REFRESH", "无效的 refresh token")
	}
	if claims.TokenType != TokenTypeRefresh {
		return apperrors.Unauthorized("AUTH_INVALID_REFRESH", "token 类型错误")
	}
	// 校验 refresh token 的 user_id 与 access token（JWTAuth 中间件注入 ctx）一致，
	// 防止已认证用户用他人 refresh token 执行跨用户登出 DoS。
	accessUserID, ok := ctx.Value(contextkeys.UserID).(int64)
	if !ok {
		return apperrors.Unauthorized("AUTH_UNAUTHORIZED", "未认证")
	}
	if claims.UserID != accessUserID {
		return apperrors.Forbidden("AUTH_TOKEN_MISMATCH", "refresh token 与当前用户不匹配")
	}
	// tryClaim 原子占用 refresh token：SETNX 成功=首次登出，失败=已登出/已轮换->401。
	// 与 Refresh 共享 blacklistKey，登出后该 token 在 Refresh 路径同样会被拒绝，状态一致。
	// Redis 故障 fail-closed：返回 503 避免故障期间 logout 静默失败导致 token 仍可用。
	claimed, err := s.tryClaim(ctx, refreshToken)
	if err != nil {
		slog.ErrorContext(ctx, "logout tryClaim failed", "err", err)
		return apperrors.ServiceUnavailable("AUTH_BLACKLIST_UNAVAILABLE", "登出服务暂不可用，请稍后重试")
	}
	if !claimed {
		return apperrors.Unauthorized("AUTH_INVALID_REFRESH", "refresh token 已失效")
	}
	return nil
}

// RequestPasswordReset 生成密码重置 token 并存入 Redis（TTL 15 分钟）。
// 用户不存在时也返回 nil（安全设计：不泄露用户是否存在）。
// Redis 故障时返回 503。
func (s *AuthService) RequestPasswordReset(ctx context.Context, username string) error {
	u, err := s.repo.GetByUsername(ctx, username)
	if err != nil {
		return fmt.Errorf("get user: %w", err)
	}
	if u == nil {
		// 安全设计：不泄露用户是否存在，静默返回成功。
		slog.WarnContext(ctx, "password reset requested for non-existent user")
		return nil
	}
	if u.IsLocked() {
		slog.WarnContext(ctx, "password reset denied: account locked", "user_id", u.ID)
		return apperrors.Locked("AUTH_ACCOUNT_LOCKED", "账户已锁定，请联系管理员")
	}
	token, err := generateResetToken()
	if err != nil {
		return fmt.Errorf("generate reset token: %w", err)
	}
	key := passwordResetKeyPrefix + token
	if err := s.rdb.Set(ctx, key, fmt.Sprintf("%d", u.ID), passwordResetTTL).Err(); err != nil {
		slog.ErrorContext(ctx, "password reset redis set failed", "err", err)
		return apperrors.ServiceUnavailable("AUTH_RESET_UNAVAILABLE", "密码重置服务暂不可用，请稍后重试")
	}
	slog.InfoContext(ctx, "password reset token issued", "user_id", u.ID)
	return nil
}

// ConfirmPasswordReset 校验重置 token 并更新密码。
// token 无效或过期返回 400；密码强度不足返回 400。
// 成功后删除 Redis 中的 token（一次性使用）。
func (s *AuthService) ConfirmPasswordReset(ctx context.Context, token, newPassword string) error {
	if err := validatePasswordStrength(newPassword); err != nil {
		return err
	}
	key := passwordResetKeyPrefix + token
	userIDStr, err := s.rdb.Get(ctx, key).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return apperrors.BadRequest("AUTH_RESET_TOKEN_INVALID", "重置链接无效或已过期")
		}
		slog.ErrorContext(ctx, "password reset redis get failed", "err", err)
		return apperrors.ServiceUnavailable("AUTH_RESET_UNAVAILABLE", "密码重置服务暂不可用，请稍后重试")
	}
	var userID int64
	if _, err := fmt.Sscanf(userIDStr, "%d", &userID); err != nil {
		return apperrors.BadRequest("AUTH_RESET_TOKEN_INVALID", "重置链接无效或已过期")
	}
	hash, err := crypto.HashPassword(newPassword, s.cfg.Argon2)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	if err := s.repo.UpdatePasswordHash(ctx, userID, hash); err != nil {
		return fmt.Errorf("update password: %w", err)
	}
	// 删除已使用的 token（一次性）。Del 失败时 fail-closed：token 残留可被重复使用重置密码。
	if err := s.rdb.Del(ctx, key).Err(); err != nil {
		slog.ErrorContext(ctx, "password reset token delete failed, token may be reusable", "err", err, "key", key)
		return apperrors.ServiceUnavailable("AUTH_RESET_UNAVAILABLE", "密码重置完成但清理失败，请联系管理员")
	}
	slog.InfoContext(ctx, "password reset success", "user_id", userID)
	return nil
}

// ChangePassword 已登录用户修改自己的密码。
// 校验旧密码正确（防止凭被盗 access token 改密）、新密码强度，然后更新哈希。
// userID 来自 JWT 中间件注入的 ctx，不由请求体传入--避免越权改他人密码。
func (s *AuthService) ChangePassword(ctx context.Context, userID int64, oldPassword, newPassword string) error {
	u, err := s.repo.GetByID(ctx, userID)
	if err != nil {
		return fmt.Errorf("get user: %w", err)
	}
	if u == nil {
		return apperrors.NotFound("AUTH_USER_NOT_FOUND", "用户不存在")
	}
	if err := crypto.ComparePasswordAndPassword(u.PasswordHash, oldPassword); err != nil {
		slog.WarnContext(ctx, "change password failed: wrong old password", "user_id", userID)
		return apperrors.Unauthorized("AUTH_OLD_PASSWORD_WRONG", "原密码错误")
	}
	if err := validatePasswordStrength(newPassword); err != nil {
		return err
	}
	hash, err := crypto.HashPassword(newPassword, s.cfg.Argon2)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	if err := s.repo.UpdatePasswordHash(ctx, userID, hash); err != nil {
		return fmt.Errorf("update password: %w", err)
	}
	slog.InfoContext(ctx, "password changed", "user_id", userID)
	return nil
}

// GetProfile 读取已登录用户的个人资料。
func (s *AuthService) GetProfile(ctx context.Context, userID int64) (*ProfileDTO, error) {
	u, err := s.repo.GetByID(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("get user: %w", err)
	}
	if u == nil {
		return nil, apperrors.NotFound("AUTH_USER_NOT_FOUND", "用户不存在")
	}
	return &ProfileDTO{
		ID: u.ID, Username: u.Username, Role: u.Role, Phone: u.Phone,
		DateOfBirth: u.DateOfBirth, Gender: u.Gender, EmergencyContact: u.EmergencyContact,
		EmergencyPhone: u.EmergencyPhone, DeptID: u.PrimaryDeptID,
	}, nil
}

// UpdateProfile 更新已登录用户的个人资料（phone/date_of_birth/gender/emergency_contact/emergency_phone）。
// 用户名为登录凭证不可自改（改用户名需管理员介入，避免凭证混乱）。
func (s *AuthService) UpdateProfile(ctx context.Context, userID int64, phone string, dateOfBirth *time.Time,
	gender, emergencyContact, emergencyPhone string) (*ProfileDTO, error) {
	if len(phone) > phoneMaxLen {
		return nil, apperrors.Validation("AUTH_PHONE_TOO_LONG", "手机号过长")
	}
	if !validGender(gender) {
		return nil, apperrors.Validation("AUTH_GENDER_INVALID", "性别无效")
	}
	if len(emergencyContact) > emergencyContactMaxLen {
		return nil, apperrors.Validation("AUTH_EMERGENCY_CONTACT_TOO_LONG", "紧急联系人过长")
	}
	if len(emergencyPhone) > emergencyPhoneMaxLen {
		return nil, apperrors.Validation("AUTH_EMERGENCY_PHONE_TOO_LONG", "紧急联系电话过长")
	}
	u, err := s.repo.GetByID(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("get user: %w", err)
	}
	if u == nil {
		return nil, apperrors.NotFound("AUTH_USER_NOT_FOUND", "用户不存在")
	}
	if err := s.repo.UpdateProfile(ctx, userID, phone, dateOfBirth, gender,
		emergencyContact, emergencyPhone); err != nil {
		return nil, fmt.Errorf("update profile: %w", err)
	}
	return s.GetProfile(ctx, userID)
}

// ListAccounts 科室管理范围覆盖主科室和兼任科室，不得由查询参数指定。
func (s *AuthService) ListAccounts(ctx context.Context, actorRole string, actorDeptID int64,
	limit, offset int, filter entity.AccountFilter) ([]AccountDTO, int64, error) {
	var memberDeptID *int64
	if actorRole != constants.RoleSuperAdmin {
		if actorRole != constants.RoleDeptAdmin || actorDeptID <= 0 {
			return nil, 0, apperrors.Forbidden("AUTH_FORBIDDEN_DEPT", "无权查询账户")
		}
		memberDeptID = &actorDeptID
		filter.IncludeDeleted = false
	}
	if filter.Role != "" && !validRole(filter.Role) {
		return nil, 0, apperrors.BadRequest("AUTH_ROLE_INVALID", "角色无效")
	}
	switch filter.Status {
	case "", "active", "locked":
	case "deleted":
		if actorRole != constants.RoleSuperAdmin {
			return nil, 0, apperrors.Forbidden("AUTH_FORBIDDEN_DEPT", "无权查询已删除账户")
		}
		filter.IncludeDeleted = true
	default:
		return nil, 0, apperrors.BadRequest("AUTH_STATUS_INVALID", "账户状态无效")
	}
	users, total, err := s.repo.List(ctx, memberDeptID, limit, offset, filter)
	if err != nil {
		return nil, 0, fmt.Errorf("list users: %w", err)
	}
	dtos := make([]AccountDTO, 0, len(users))
	for _, u := range users {
		dtos = append(dtos, accountDTO(u))
	}
	return dtos, total, nil
}

// CreateAccount 管理员创建账户。
// 权限收口：非 SUPER_ADMIN 不得创建管理员角色（SUPER_ADMIN/DEPT_ADMIN）账户，防止 DEPT_ADMIN 提权。
// deptID 为绑定主科室；>0 时写入 user_departments。非 SUPER_ADMIN 只能绑定本科室（防跨科室越权）。
func (s *AuthService) CreateAccount(
	ctx context.Context, actorRole string, actorDeptID int64, username, password, role string, deptID int64,
) (*AccountDTO, error) {
	if err := validateAccountCreation(actorRole, actorDeptID, username, password, role, deptID); err != nil {
		return nil, err
	}
	hash, err := crypto.HashPassword(password, s.cfg.Argon2)
	if err != nil {
		return nil, fmt.Errorf("hash password: %w", err)
	}
	// 创建账户与绑定主科室必须原子：绑定失败（无效科室 ID 外键冲突 / DB 错误）时
	// 不得留下可登录但无科室的医护账户（P1：无科室账户曾导致跨科室越权）。
	var u *entity.User
	if deptID > 0 {
		u, err = s.repo.CreateWithPrimaryDept(ctx, username, hash, role, deptID)
	} else {
		u, err = s.repo.Create(ctx, username, hash, role)
	}
	if err != nil {
		if postgres.IsUniqueViolation(err) {
			return nil, apperrors.Conflict("AUTH_USERNAME_EXISTS", "用户名已存在")
		}
		return nil, fmt.Errorf("create user: %w", err)
	}
	if deptID > 0 {
		// 重新加载用户以填充主科室名（JOIN departments）。
		u, err = s.repo.GetByID(ctx, u.ID)
		if err != nil {
			return nil, fmt.Errorf("reload user: %w", err)
		}
	}
	slog.InfoContext(ctx, "account created", "actor_role", actorRole, "user_id", u.ID, "role", role, "dept_id", deptID)
	dto := accountDTO(u)
	return &dto, nil
}

// SetAccountActive 管理员锁定（active=false）/解锁（active=true）账户。
// 安全约束：不可锁定自己；非 SUPER_ADMIN 不得操作管理员角色账户；
// DEPT_ADMIN 仅可操作本科室账户（防跨科室账户 DoS）。
func (s *AuthService) SetAccountActive(
	ctx context.Context, actorID int64, actorRole string, actorDeptID int64, targetID int64, active bool,
) error {
	if actorID == targetID {
		return apperrors.Conflict("AUTH_SELF_LOCK", "不能锁定或解锁自己的账户")
	}
	target, err := s.repo.GetByID(ctx, targetID)
	if err != nil {
		return fmt.Errorf("get target user: %w", err)
	}
	if target == nil {
		return apperrors.NotFound("AUTH_USER_NOT_FOUND", "用户不存在")
	}
	if constants.IsAdmin(target.Role) && actorRole != constants.RoleSuperAdmin {
		return apperrors.Forbidden("AUTH_FORBIDDEN_ROLE", "无权操作管理员账户")
	}
	if actorRole == constants.RoleDeptAdmin && target.PrimaryDeptID != actorDeptID {
		return apperrors.Forbidden("AUTH_FORBIDDEN_DEPT", "无权操作其他科室的账户")
	}
	if err := s.repo.SetActive(ctx, targetID, active); err != nil {
		return fmt.Errorf("set active: %w", err)
	}
	slog.InfoContext(ctx, "account active state changed", "actor_id", actorID, "target_id", targetID, "active", active)
	return nil
}

// UpdateAccountDept 修改账户主科室（PATCH /api/staff/auth/accounts/{id}/department）。
// 权限：超管可改任意账户科室；科室管理员仅可改本科室账户，且只能改成本科室（防跨科室越权）。
// deptID 必须 >0（科室必填）；目标账户不存在返回 404。
func (s *AuthService) UpdateAccountDept(
	ctx context.Context, actorRole string, actorDeptID int64, targetID, deptID int64,
) (*AccountDTO, error) {
	if deptID <= 0 {
		return nil, apperrors.Validation("AUTH_DEPT_REQUIRED", "dept_id 不能为空")
	}
	target, err := s.repo.GetByID(ctx, targetID)
	if err != nil {
		return nil, fmt.Errorf("get target user: %w", err)
	}
	if target == nil {
		return nil, apperrors.NotFound("AUTH_USER_NOT_FOUND", "用户不存在")
	}
	// 科室管理员只能改本科室账户，且只能改成本科室。
	if actorRole == constants.RoleDeptAdmin {
		if target.PrimaryDeptID != actorDeptID {
			return nil, apperrors.Forbidden("AUTH_FORBIDDEN_DEPT", "无权操作其他科室的账户")
		}
		if deptID != actorDeptID {
			return nil, apperrors.Forbidden("AUTH_FORBIDDEN_DEPT", "只能将账户绑定到本科室")
		}
	}
	if err := s.repo.UpdatePrimaryDept(ctx, targetID, deptID); err != nil {
		return nil, fmt.Errorf("update primary dept: %w", err)
	}
	// 重新加载用户以填充新的主科室名（JOIN departments）。
	target, err = s.repo.GetByID(ctx, targetID)
	if err != nil {
		return nil, fmt.Errorf("reload user: %w", err)
	}
	slog.InfoContext(ctx, "account dept updated", "actor_role", actorRole, "target_id", targetID, "dept_id", deptID)
	dto := accountDTO(target)
	return &dto, nil
}

// SoftDeleteUser 超级管理员软删除用户。
// 安全约束：仅 SUPER_ADMIN 可执行；不可删除自己。
// 软删除同时锁定账户（is_active=false），被删除用户无法登录/刷新。
func (s *AuthService) SoftDeleteUser(ctx context.Context, actorID int64, actorRole string, targetID int64) error {
	if actorRole != constants.RoleSuperAdmin {
		return apperrors.Forbidden("AUTH_FORBIDDEN_ROLE", "仅超级管理员可删除用户")
	}
	if actorID == targetID {
		return apperrors.Conflict("AUTH_SELF_DELETE", "不能删除自己的账户")
	}
	target, err := s.repo.GetByID(ctx, targetID)
	if err != nil {
		return fmt.Errorf("get target user: %w", err)
	}
	if target == nil {
		return apperrors.NotFound("AUTH_USER_NOT_FOUND", "用户不存在")
	}
	if err := s.repo.SoftDelete(ctx, targetID); err != nil {
		return fmt.Errorf("soft delete user: %w", err)
	}
	slog.InfoContext(ctx, "user soft deleted", "actor_id", actorID, "target_id", targetID)
	return nil
}

// RestoreUser 超级管理员恢复软删除用户。
// 安全约束：仅 SUPER_ADMIN 可执行；目标必须为已删除用户。
// 恢复同时重新启用账户（is_active=true），用户可重新登录。
func (s *AuthService) RestoreUser(
	ctx context.Context, actorID int64, actorRole string, targetID int64,
) (*AccountDTO, error) {
	if actorRole != constants.RoleSuperAdmin {
		return nil, apperrors.Forbidden("AUTH_FORBIDDEN_ROLE", "仅超级管理员可恢复用户")
	}
	target, err := s.repo.GetByIDIncludeDeleted(ctx, targetID)
	if err != nil {
		return nil, fmt.Errorf("get target user: %w", err)
	}
	if target == nil {
		return nil, apperrors.NotFound("AUTH_USER_NOT_FOUND", "用户不存在")
	}
	if !target.IsDeleted {
		return nil, apperrors.Conflict("AUTH_NOT_DELETED", "该账户未被删除")
	}
	if err := s.repo.Restore(ctx, targetID); err != nil {
		return nil, fmt.Errorf("restore user: %w", err)
	}
	// 重新加载用户以返回最新状态（is_deleted/is_active）。
	target, err = s.repo.GetByID(ctx, targetID)
	if err != nil {
		return nil, fmt.Errorf("reload user: %w", err)
	}
	slog.InfoContext(ctx, "user restored", "actor_id", actorID, "target_id", targetID)
	dto := accountDTO(target)
	return &dto, nil
}

// UpdateAccountRole 超级管理员修改用户角色。
// 安全约束：仅 SUPER_ADMIN 可执行；不可修改自己的角色（防止自我降级导致失去管理权限）。
// 角色变更属提权敏感操作，收口在超管。
func (s *AuthService) UpdateAccountRole(
	ctx context.Context, actorID int64, actorRole string, targetID int64, newRole string,
) (*AccountDTO, error) {
	if actorRole != constants.RoleSuperAdmin {
		return nil, apperrors.Forbidden("AUTH_FORBIDDEN_ROLE", "仅超级管理员可修改角色")
	}
	if !validRole(newRole) {
		return nil, apperrors.BadRequest("AUTH_ROLE_INVALID", "角色无效")
	}
	if actorID == targetID {
		return nil, apperrors.Conflict("AUTH_SELF_ROLE", "不能修改自己的角色")
	}
	target, err := s.repo.GetByID(ctx, targetID)
	if err != nil {
		return nil, fmt.Errorf("get target user: %w", err)
	}
	if target == nil {
		return nil, apperrors.NotFound("AUTH_USER_NOT_FOUND", "用户不存在")
	}
	// 与 CreateAccount 的不变量一致：医护/科室管理员必须有主科室，
	// 否则患者转医护会得到无科室账户，数据隔离与检索范围失效。
	if newRole == constants.RoleDeptAdmin || newRole == constants.RoleDoctor || newRole == constants.RoleNurse {
		if target.PrimaryDeptID <= 0 {
			return nil, apperrors.Validation("AUTH_DEPT_REQUIRED", "该角色必须绑定科室")
		}
	}
	if err := s.repo.UpdateRole(ctx, targetID, newRole); err != nil {
		return nil, fmt.Errorf("update role: %w", err)
	}
	// 重新加载用户以返回最新角色。
	target, err = s.repo.GetByID(ctx, targetID)
	if err != nil {
		return nil, fmt.Errorf("reload user: %w", err)
	}
	slog.InfoContext(ctx, "account role updated", "actor_id", actorID, "target_id", targetID, "role", newRole)
	dto := accountDTO(target)
	return &dto, nil
}

// ResetUserPassword 超级管理员重置用户密码。
// 安全约束：仅 SUPER_ADMIN 可执行；不可重置自己密码（用 change-password 自助）。
// 重置后用户需用新密码重新登录。
func (s *AuthService) ResetUserPassword(ctx context.Context, actorID int64,
	actorRole string, targetID int64, newPassword string) error {
	if actorRole != constants.RoleSuperAdmin {
		return apperrors.Forbidden("AUTH_FORBIDDEN_ROLE", "仅超级管理员可重置用户密码")
	}
	if actorID == targetID {
		return apperrors.Conflict("AUTH_SELF_RESET", "不能重置自己的密码，请使用修改密码功能")
	}
	if err := validatePasswordStrength(newPassword); err != nil {
		return err
	}
	target, err := s.repo.GetByID(ctx, targetID)
	if err != nil {
		return fmt.Errorf("get target user: %w", err)
	}
	if target == nil {
		return apperrors.NotFound("AUTH_USER_NOT_FOUND", "用户不存在")
	}
	hash, err := crypto.HashPassword(newPassword, s.cfg.Argon2)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	if err := s.repo.UpdatePasswordHash(ctx, targetID, hash); err != nil {
		return fmt.Errorf("update password: %w", err)
	}
	slog.InfoContext(ctx, "user password reset by admin", "actor_id", actorID, "target_id", targetID)
	return nil
}

// accountDTO 将 User 实体映射为 AccountDTO（剥离 password_hash 等敏感字段）。
func accountDTO(u *entity.User) AccountDTO {
	return AccountDTO{
		ID:               u.ID,
		Username:         u.Username,
		Role:             u.Role,
		Phone:            u.Phone,
		DateOfBirth:      u.DateOfBirth,
		Gender:           u.Gender,
		EmergencyContact: u.EmergencyContact,
		EmergencyPhone:   u.EmergencyPhone,
		PrimaryDeptID:    u.PrimaryDeptID,
		PrimaryDeptName:  u.PrimaryDeptName,
		IsActive:         u.IsActive,
		IsDeleted:        u.IsDeleted,
		CreatedAt:        u.CreatedAt,
	}
}

// validRole 校验角色是否为系统定义的合法角色。
func validRole(role string) bool {
	switch role {
	case constants.RoleSuperAdmin, constants.RoleDeptAdmin, constants.RoleDoctor,
		constants.RoleNurse, constants.RolePatient:
		return true
	default:
		return false
	}
}

// validGender 校验性别是否为合法值（空串允许，表示未设置）。
func validGender(gender string) bool {
	switch gender {
	case "", "male", "female", "other":
		return true
	default:
		return false
	}
}

// generateResetToken 生成 32 字节的密码重置 token（hex 编码，64 字符）。
func generateResetToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// tryClaim 原子占用 refresh token：SETNX 成功表示首次占用，失败表示已被占用。
// 用于 Refresh 轮换与 Logout 占用：用单步原子操作替代 isBlacklisted+blacklist 两步，消除 TOCTOU 竞态。
// 返回 (true, nil) = 占用成功；(false, nil) = 已被占用；(false, err) = Redis 故障。
func (s *AuthService) tryClaim(ctx context.Context, refreshToken string) (bool, error) {
	ok, err := s.rdb.SetNX(ctx, blacklistKey(refreshToken), "1", s.issuer.RefreshTTL()).Result()
	if err != nil {
		return false, err
	}
	return ok, nil
}

// blacklistKey 生成 refresh token 的 Redis 黑名单 key。
// 用 SHA-256 摘要而非全量 token：Redis 内存常驻 key/value，存全量 token 等于在 Redis 中
// 留存可重放的 refresh token（Redis 持久化/泄露即重放风险）；摘要不可逆，仅作占用标记。
func blacklistKey(token string) string {
	sum := sha256.Sum256([]byte(token))
	return blacklistKeyPrefix + hex.EncodeToString(sum[:])
}

func validateUsername(username string) error {
	n := len(username)
	if n < usernameMinLen || n > usernameMaxLen {
		return apperrors.Validation("AUTH_USERNAME_INVALID", "用户名长度需为 3-64 字符")
	}
	for _, c := range username {
		if !unicode.IsLetter(c) && !unicode.IsDigit(c) && c != '_' {
			return apperrors.Validation("AUTH_USERNAME_INVALID", "用户名仅允许字母、数字、下划线")
		}
	}
	return nil
}

func validatePasswordStrength(password string) error {
	if len(password) < passwordMinLen {
		return apperrors.Validation("AUTH_PASSWORD_WEAK", "密码至少 8 位，需含字母和数字")
	}
	hasLetter, hasDigit := false, false
	for _, c := range password {
		switch {
		case unicode.IsLetter(c):
			hasLetter = true
		case unicode.IsDigit(c):
			hasDigit = true
		}
	}
	if !hasLetter || !hasDigit {
		return apperrors.Validation("AUTH_PASSWORD_WEAK", "密码至少 8 位，需含字母和数字")
	}
	return nil
}

func validateAccountCreation(actorRole string, actorDeptID int64, username, password, role string, deptID int64) error {
	if !validRole(role) {
		return apperrors.BadRequest("AUTH_ROLE_INVALID", "角色无效")
	}
	if constants.IsAdmin(role) && actorRole != constants.RoleSuperAdmin {
		return apperrors.Forbidden("AUTH_FORBIDDEN_ROLE", "无权创建管理员账户")
	}
	if err := validateUsername(username); err != nil {
		return err
	}
	if err := validatePasswordStrength(password); err != nil {
		return err
	}
	// 医护/科室管理员必须绑定具体科室：deptID=0 会生成无科室账户，
	// 其数据隔离与科室检索范围失效（P2：无科室账户曾导致跨科室越权）。
	if deptID <= 0 && (role == constants.RoleDeptAdmin || role == constants.RoleDoctor || role == constants.RoleNurse) {
		return apperrors.Validation("AUTH_DEPT_REQUIRED", "该角色必须绑定科室")
	}
	// 非超管只能给本科室绑定科室（防跨科室越权）；0 不再视为合法绕过。
	if actorRole != constants.RoleSuperAdmin && deptID != actorDeptID {
		return apperrors.Forbidden("AUTH_FORBIDDEN_DEPT", "只能绑定本科室")
	}
	return nil
}
