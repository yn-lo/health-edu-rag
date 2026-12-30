package service

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"health-edu-rag/internal/domain/auth/entity"
	"health-edu-rag/internal/platform/crypto"
	"health-edu-rag/internal/platform/postgres"
	"health-edu-rag/internal/shared/constants"
	apperrors "health-edu-rag/internal/shared/errors"
)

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
