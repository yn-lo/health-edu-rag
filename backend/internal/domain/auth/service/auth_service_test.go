// auth_service_test.go — AuthService 密码重置核心单元测试。
// 覆盖 RequestPasswordReset / ConfirmPasswordReset 关键路径。
package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"health-edu-rag/internal/config"
	"health-edu-rag/internal/domain/auth/entity"
	"health-edu-rag/internal/middleware"
	"health-edu-rag/internal/platform/crypto"
	"health-edu-rag/internal/shared/constants"
	apperrors "health-edu-rag/internal/shared/errors"
)

// ============================================================================
// Mock 手写（interface 隐式实现，conventions.md §5）
// ============================================================================

type mockUserRepo struct {
	user         *entity.User
	getErr       error
	createUser   *entity.User
	createErr    error
	updatePwdErr error
	gotUpdateID  int64
	gotUpdatePwd string

	updateProfileErr error
	gotProfileID     int64
	gotProfilePhone  string
	gotProfileDOB    *time.Time
	gotProfileGender string
	gotProfileEC     string
	gotProfileEP     string

	setActiveErr error
	gotActiveID  int64
	gotActive    bool

	softDeleteErr error
	gotDeleteID   int64

	restoreErr   error
	gotRestoreID int64

	updateRoleErr error
	gotRoleID     int64
	gotRole       string

	listUsers []*entity.User
	listTotal int64
	listErr   error

	memberDeptID *int64
	filter       entity.AccountFilter
}

func (m *mockUserRepo) GetByUsername(_ context.Context, _ string) (*entity.User, error) {
	return m.user, m.getErr
}

func (m *mockUserRepo) GetByID(_ context.Context, _ int64) (*entity.User, error) {
	// 模拟真实实现：GetByID 仅返回未删除用户。
	if m.user != nil && m.user.IsDeleted {
		return nil, nil
	}
	return m.user, m.getErr
}

func (m *mockUserRepo) GetByIDIncludeDeleted(_ context.Context, _ int64) (*entity.User, error) {
	return m.user, m.getErr
}

func (m *mockUserRepo) Create(_ context.Context, _, _, _ string) (*entity.User, error) {
	return m.createUser, m.createErr
}

func (m *mockUserRepo) CreateWithPrimaryDept(_ context.Context, _, _, _ string, _ int64) (*entity.User, error) {
	return m.createUser, m.createErr
}

func (m *mockUserRepo) UpdatePrimaryDept(_ context.Context, _, _ int64) error {
	return nil
}

func (m *mockUserRepo) UpdatePasswordHash(_ context.Context, userID int64, passwordHash string) error {
	m.gotUpdateID = userID
	m.gotUpdatePwd = passwordHash
	return m.updatePwdErr
}

func (m *mockUserRepo) UpdateProfile(_ context.Context, userID int64, phone string,
	dateOfBirth *time.Time, gender, emergencyContact, emergencyPhone string) error {
	m.gotProfileID = userID
	m.gotProfilePhone = phone
	m.gotProfileDOB = dateOfBirth
	m.gotProfileGender = gender
	m.gotProfileEC = emergencyContact
	m.gotProfileEP = emergencyPhone
	// 同步更新 user 实体，使后续 GetByID（由 GetProfile 调用）返回更新后的数据。
	if m.user != nil {
		m.user.Phone = phone
		m.user.DateOfBirth = dateOfBirth
		m.user.Gender = gender
		m.user.EmergencyContact = emergencyContact
		m.user.EmergencyPhone = emergencyPhone
	}
	return m.updateProfileErr
}

func (m *mockUserRepo) SetActive(_ context.Context, userID int64, active bool) error {
	m.gotActiveID = userID
	m.gotActive = active
	return m.setActiveErr
}

func (m *mockUserRepo) SoftDelete(_ context.Context, userID int64) error {
	m.gotDeleteID = userID
	return m.softDeleteErr
}

func (m *mockUserRepo) Restore(_ context.Context, userID int64) error {
	m.gotRestoreID = userID
	// 模拟真实实现：恢复后重新启用账户，后续 GetByID 能重新查到。
	if m.user != nil {
		m.user.IsDeleted = false
		m.user.IsActive = true
	}
	return m.restoreErr
}

func (m *mockUserRepo) UpdateRole(_ context.Context, userID int64, role string) error {
	m.gotRoleID = userID
	m.gotRole = role
	return m.updateRoleErr
}

func (m *mockUserRepo) List(_ context.Context, scope *int64, _, _ int, f entity.AccountFilter) ([]*entity.User, int64, error) {
	m.memberDeptID, m.filter = scope, f
	return m.listUsers, m.listTotal, m.listErr
}

// mockRedis 实现 RedisClient 接口，用内存 map 模拟。
type mockRedis struct {
	store map[string]string
	ttls  map[string]time.Duration
	// 错误注入。
	getErr error
	setErr error
	delErr error
}

func newMockRedis() *mockRedis {
	return &mockRedis{store: make(map[string]string), ttls: make(map[string]time.Duration)}
}

func (m *mockRedis) Set(_ context.Context, key string, value any, expiration time.Duration) *redis.StatusCmd {
	if m.setErr != nil {
		return redis.NewStatusResult("", m.setErr)
	}
	m.store[key] = fmt.Sprintf("%v", value)
	m.ttls[key] = expiration
	return redis.NewStatusResult("OK", nil)
}

func (m *mockRedis) Get(_ context.Context, key string) *redis.StringCmd {
	if m.getErr != nil {
		return redis.NewStringResult("", m.getErr)
	}
	v, ok := m.store[key]
	if !ok {
		return redis.NewStringResult("", redis.Nil)
	}
	return redis.NewStringResult(v, nil)
}

func (m *mockRedis) SetNX(_ context.Context, key string, value any, _ time.Duration) *redis.BoolCmd {
	if m.setErr != nil {
		return redis.NewBoolResult(false, m.setErr)
	}
	_, exists := m.store[key]
	if !exists {
		m.store[key] = fmt.Sprintf("%v", value)
	}
	return redis.NewBoolResult(!exists, nil)
}

func (m *mockRedis) Del(_ context.Context, keys ...string) *redis.IntCmd {
	if m.delErr != nil {
		return redis.NewIntResult(0, m.delErr)
	}
	var count int64
	for _, k := range keys {
		if _, ok := m.store[k]; ok {
			delete(m.store, k)
			count++
		}
	}
	return redis.NewIntResult(count, nil)
}

// ============================================================================
// RequestPasswordReset 测试
// ============================================================================

func TestRequestPasswordReset_UserNotFound_ReturnsNil(t *testing.T) {
	repo := &mockUserRepo{user: nil}
	svc := newTestAuthService(repo, nil)
	err := svc.RequestPasswordReset(context.Background(), "nonexistent")
	if err != nil {
		t.Fatalf("期望 nil（安全设计：不泄露用户是否存在），实际 %v", err)
	}
}

func TestRequestPasswordReset_AccountLocked_Returns423(t *testing.T) {
	repo := &mockUserRepo{user: &entity.User{ID: 1, IsActive: false}}
	svc := newTestAuthService(repo, nil)
	err := svc.RequestPasswordReset(context.Background(), "locked")
	assertAppErr(t, err, 423, "AUTH_ACCOUNT_LOCKED")
}

func TestRequestPasswordReset_HappyPath_StoresToken(t *testing.T) {
	repo := &mockUserRepo{user: &entity.User{ID: 42, IsActive: true, Username: "alice"}}
	rdb := newMockRedis()
	svc := newTestAuthService(repo, rdb)
	err := svc.RequestPasswordReset(context.Background(), "alice")
	if err != nil {
		t.Fatalf("期望 nil，实际 %v", err)
	}
	// 验证 Redis 中存入了 token（key 前缀匹配，value = "42"）。
	found := false
	for k, v := range rdb.store {
		if len(k) > len(passwordResetKeyPrefix) && k[:len(passwordResetKeyPrefix)] == passwordResetKeyPrefix && v == "42" {
			found = true
			break
		}
	}
	if !found {
		t.Error("期望 Redis 中存储 password_reset:<token> -> \"42\"")
	}
}

func TestRequestPasswordReset_RedisDown_Returns503(t *testing.T) {
	repo := &mockUserRepo{user: &entity.User{ID: 1, IsActive: true}}
	rdb := newMockRedis()
	rdb.setErr = errors.New("redis connection refused")
	svc := newTestAuthService(repo, rdb)
	err := svc.RequestPasswordReset(context.Background(), "alice")
	assertAppErr(t, err, 503, "AUTH_RESET_UNAVAILABLE")
}

// ============================================================================
// ConfirmPasswordReset 测试
// ============================================================================

func TestConfirmPasswordReset_WeakPassword_Returns422(t *testing.T) {
	repo := &mockUserRepo{}
	svc := newTestAuthService(repo, nil)
	err := svc.ConfirmPasswordReset(context.Background(), "sometoken", "123")
	assertAppErr(t, err, 422, "AUTH_PASSWORD_WEAK")
}

func TestConfirmPasswordReset_InvalidToken_Returns400(t *testing.T) {
	repo := &mockUserRepo{}
	rdb := newMockRedis()
	// 不预置 token → mock Get 返回 redis.Nil（模拟 key 不存在）。
	svc := newTestAuthService(repo, rdb)
	err := svc.ConfirmPasswordReset(context.Background(), "badtoken", "NewPass123")
	assertAppErr(t, err, 400, "AUTH_RESET_TOKEN_INVALID")
}

func TestConfirmPasswordReset_HappyPath_UpdatesPassword(t *testing.T) {
	repo := &mockUserRepo{}
	rdb := newMockRedis()
	rdb.store[passwordResetKeyPrefix+"validtoken"] = "42"
	svc := newTestAuthService(repo, rdb)
	err := svc.ConfirmPasswordReset(context.Background(), "validtoken", "NewPass123")
	if err != nil {
		t.Fatalf("期望 nil，实际 %v", err)
	}
	if repo.gotUpdateID != 42 {
		t.Errorf("期望 UpdatePasswordHash userID=42，实际 %d", repo.gotUpdateID)
	}
	if repo.gotUpdatePwd == "" {
		t.Error("期望 passwordHash 非空")
	}
	// token 已被删除（一次性）。
	if _, ok := rdb.store[passwordResetKeyPrefix+"validtoken"]; ok {
		t.Error("期望 token 已被删除（一次性使用）")
	}
}

func TestConfirmPasswordReset_RepoDown_PropagatesError(t *testing.T) {
	repo := &mockUserRepo{updatePwdErr: errors.New("db connection lost")}
	rdb := newMockRedis()
	rdb.store[passwordResetKeyPrefix+"tok"] = "1"
	svc := newTestAuthService(repo, rdb)
	err := svc.ConfirmPasswordReset(context.Background(), "tok", "NewPass123")
	if err == nil {
		t.Fatal("期望 error，实际 nil")
	}
}

// ============================================================================
// ChangePassword 测试
// ============================================================================

func TestChangePassword_UserNotFound_Returns404(t *testing.T) {
	repo := &mockUserRepo{user: nil}
	svc := newTestAuthService(repo, nil)
	err := svc.ChangePassword(context.Background(), 99, "OldPass123", "NewPass123")
	assertAppErr(t, err, 404, "AUTH_USER_NOT_FOUND")
}

func TestChangePassword_WrongOldPassword_Returns401(t *testing.T) {
	hash, _ := crypto.HashPassword("CorrectOld1", testConfig().Argon2)
	repo := &mockUserRepo{user: &entity.User{ID: 1, PasswordHash: hash}}
	svc := newTestAuthService(repo, nil)
	err := svc.ChangePassword(context.Background(), 1, "WrongOld123", "NewPass123")
	assertAppErr(t, err, 401, "AUTH_OLD_PASSWORD_WRONG")
}

func TestChangePassword_WeakNewPassword_Returns422(t *testing.T) {
	hash, _ := crypto.HashPassword("OldPass123", testConfig().Argon2)
	repo := &mockUserRepo{user: &entity.User{ID: 1, PasswordHash: hash}}
	svc := newTestAuthService(repo, nil)
	err := svc.ChangePassword(context.Background(), 1, "OldPass123", "123")
	assertAppErr(t, err, 422, "AUTH_PASSWORD_WEAK")
}

func TestChangePassword_HappyPath_UpdatesHash(t *testing.T) {
	hash, _ := crypto.HashPassword("OldPass123", testConfig().Argon2)
	repo := &mockUserRepo{user: &entity.User{ID: 7, PasswordHash: hash}}
	svc := newTestAuthService(repo, nil)
	err := svc.ChangePassword(context.Background(), 7, "OldPass123", "NewPass456")
	if err != nil {
		t.Fatalf("期望 nil，实际 %v", err)
	}
	if repo.gotUpdateID != 7 {
		t.Errorf("期望 UpdatePasswordHash userID=7，实际 %d", repo.gotUpdateID)
	}
	if repo.gotUpdatePwd == "" || repo.gotUpdatePwd == hash {
		t.Error("期望 passwordHash 已更新为新哈希")
	}
}

func TestChangePassword_RepoDown_PropagatesError(t *testing.T) {
	hash, _ := crypto.HashPassword("OldPass123", testConfig().Argon2)
	repo := &mockUserRepo{user: &entity.User{ID: 1, PasswordHash: hash}, updatePwdErr: errors.New("db down")}
	svc := newTestAuthService(repo, nil)
	err := svc.ChangePassword(context.Background(), 1, "OldPass123", "NewPass456")
	if err == nil {
		t.Fatal("期望 error，实际 nil")
	}
}

// ============================================================================
// GetProfile 测试
// ============================================================================

func TestGetProfile_UserNotFound_Returns404(t *testing.T) {
	repo := &mockUserRepo{user: nil}
	svc := newTestAuthService(repo, nil)
	_, err := svc.GetProfile(context.Background(), 99)
	assertAppErr(t, err, 404, "AUTH_USER_NOT_FOUND")
}

func TestGetProfile_HappyPath_ReturnsDTO(t *testing.T) {
	repo := &mockUserRepo{user: &entity.User{ID: 5, Username: "alice", Role: constants.RolePatient, Phone: "13800138000"}}
	svc := newTestAuthService(repo, nil)
	dto, err := svc.GetProfile(context.Background(), 5)
	if err != nil {
		t.Fatalf("期望 nil，实际 %v", err)
	}
	if dto.ID != 5 || dto.Username != "alice" || dto.Role != constants.RolePatient || dto.Phone != "13800138000" {
		t.Errorf("DTO 字段不匹配: %+v", dto)
	}
}

// ============================================================================
// UpdateProfile 测试
// ============================================================================

func TestUpdateProfile_PhoneTooLong_Returns422(t *testing.T) {
	repo := &mockUserRepo{user: &entity.User{ID: 1}}
	svc := newTestAuthService(repo, nil)
	longPhone := strings.Repeat("1", 21)
	_, err := svc.UpdateProfile(context.Background(), 1, longPhone, nil, "", "", "")
	assertAppErr(t, err, 422, "AUTH_PHONE_TOO_LONG")
}

func TestUpdateProfile_InvalidGender_Returns422(t *testing.T) {
	repo := &mockUserRepo{user: &entity.User{ID: 1}}
	svc := newTestAuthService(repo, nil)
	_, err := svc.UpdateProfile(context.Background(), 1, "", nil, "invalid", "", "")
	assertAppErr(t, err, 422, "AUTH_GENDER_INVALID")
}

func TestUpdateProfile_EmergencyContactTooLong_Returns422(t *testing.T) {
	repo := &mockUserRepo{user: &entity.User{ID: 1}}
	svc := newTestAuthService(repo, nil)
	longContact := strings.Repeat("张", 65)
	_, err := svc.UpdateProfile(context.Background(), 1, "", nil, "", longContact, "")
	assertAppErr(t, err, 422, "AUTH_EMERGENCY_CONTACT_TOO_LONG")
}

func TestUpdateProfile_EmergencyPhoneTooLong_Returns422(t *testing.T) {
	repo := &mockUserRepo{user: &entity.User{ID: 1}}
	svc := newTestAuthService(repo, nil)
	longPhone := strings.Repeat("1", 21)
	_, err := svc.UpdateProfile(context.Background(), 1, "", nil, "", "", longPhone)
	assertAppErr(t, err, 422, "AUTH_EMERGENCY_PHONE_TOO_LONG")
}

func TestUpdateProfile_UserNotFound_Returns404(t *testing.T) {
	repo := &mockUserRepo{user: nil}
	svc := newTestAuthService(repo, nil)
	_, err := svc.UpdateProfile(context.Background(), 99, "", nil, "", "", "")
	assertAppErr(t, err, 404, "AUTH_USER_NOT_FOUND")
}

func TestUpdateProfile_HappyPath_ReturnsUpdatedDTO(t *testing.T) {
	repo := &mockUserRepo{user: &entity.User{ID: 3, Username: "bob", Role: constants.RoleDoctor}}
	svc := newTestAuthService(repo, nil)
	dto, err := svc.UpdateProfile(context.Background(), 3, "13800138000", nil, "male", "张三", "13900139000")
	if err != nil {
		t.Fatalf("期望 nil，实际 %v", err)
	}
	if dto.Phone != "13800138000" {
		t.Errorf("期望 phone 已更新，实际 %s", dto.Phone)
	}
	if repo.gotProfileID != 3 || repo.gotProfilePhone != "13800138000" || repo.gotProfileGender != "male" || repo.gotProfileEC != "张三" || repo.gotProfileEP != "13900139000" {
		t.Errorf("期望 repo.UpdateProfile(3, 13800138000, male, 张三, 13900139000)，实际 (%d, %s, %s, %s, %s)", repo.gotProfileID, repo.gotProfilePhone, repo.gotProfileGender, repo.gotProfileEC, repo.gotProfileEP)
	}
}

func TestUpdateProfile_RepoDown_PropagatesError(t *testing.T) {
	repo := &mockUserRepo{user: &entity.User{ID: 1}, updateProfileErr: errors.New("db down")}
	svc := newTestAuthService(repo, nil)
	_, err := svc.UpdateProfile(context.Background(), 1, "", nil, "", "", "")
	if err == nil {
		t.Fatal("期望 error，实际 nil")
	}
}

// ============================================================================
// ListAccounts 测试
// ============================================================================

func TestListAccounts_HappyPath_ReturnsDTOs(t *testing.T) {
	now := time.Now()
	repo := &mockUserRepo{
		listUsers: []*entity.User{
			{ID: 1, Username: "admin", Role: constants.RoleSuperAdmin, IsActive: true, CreatedAt: now},
			{ID: 2, Username: "patient1", Role: constants.RolePatient, IsActive: false, CreatedAt: now},
		},
		listTotal: 2,
	}
	svc := newTestAuthService(repo, nil)
	dtos, total, err := svc.ListAccounts(context.Background(), constants.RoleSuperAdmin, 0, 20, 0, entity.AccountFilter{})
	if err != nil {
		t.Fatalf("期望 nil，实际 %v", err)
	}
	if total != 2 || len(dtos) != 2 {
		t.Fatalf("期望 total=2 len=2，实际 total=%d len=%d", total, len(dtos))
	}
	if dtos[0].Username != "admin" || dtos[1].IsActive != false {
		t.Errorf("DTO 字段不匹配: %+v", dtos)
	}
}

func TestListAccounts_FilterScope(t *testing.T) {
	repo := &mockUserRepo{}
	svc := newTestAuthService(repo, nil)
	filter := entity.AccountFilter{
		PrimaryDeptID: 23, IncludeDeleted: true, Search: "Li_", Role: constants.RoleNurse, Status: "locked",
	}
	_, _, err := svc.ListAccounts(context.Background(), constants.RoleDeptAdmin, 8, 20, 0, filter)
	if err != nil {
		t.Fatal(err)
	}
	filter.IncludeDeleted = false
	if repo.memberDeptID == nil || *repo.memberDeptID != 8 || repo.filter != filter {
		t.Fatalf("筛选不得改变科室范围或显示已删除用户: %+v", repo.filter)
	}
	filter.Status = "deleted"
	_, _, err = svc.ListAccounts(context.Background(), constants.RoleDeptAdmin, 8, 20, 0, filter)
	assertAppErr(t, err, 403, "AUTH_FORBIDDEN_DEPT")
	_, _, err = svc.ListAccounts(context.Background(), constants.RoleSuperAdmin, 0, 20, 0, filter)
	if err != nil || repo.memberDeptID != nil || !repo.filter.IncludeDeleted {
		t.Fatalf("超管查已删除用户失败: %v", err)
	}
	filter.Status = "unknown"
	_, _, err = svc.ListAccounts(context.Background(), constants.RoleSuperAdmin, 0, 20, 0, filter)
	assertAppErr(t, err, 400, "AUTH_STATUS_INVALID")
	filter.Status, filter.Role = "", "unknown"
	_, _, err = svc.ListAccounts(context.Background(), constants.RoleSuperAdmin, 0, 20, 0, filter)
	assertAppErr(t, err, 400, "AUTH_ROLE_INVALID")
}

func TestListAccounts_RepoDown_PropagatesError(t *testing.T) {
	repo := &mockUserRepo{listErr: errors.New("db down")}
	svc := newTestAuthService(repo, nil)
	_, _, err := svc.ListAccounts(context.Background(), constants.RoleSuperAdmin, 0, 20, 0, entity.AccountFilter{})
	if err == nil {
		t.Fatal("期望 error，实际 nil")
	}
}

// ============================================================================
// CreateAccount 测试
// ============================================================================

func TestCreateAccount_InvalidRole_Returns400(t *testing.T) {
	repo := &mockUserRepo{}
	svc := newTestAuthService(repo, nil)
	_, err := svc.CreateAccount(context.Background(), constants.RoleSuperAdmin, 0, "newuser", "Pass1234", "INVALID_ROLE", 0)
	assertAppErr(t, err, 400, "AUTH_ROLE_INVALID")
}

func TestCreateAccount_NonSuperAdminCreatesAdmin_Returns403(t *testing.T) {
	repo := &mockUserRepo{}
	svc := newTestAuthService(repo, nil)
	_, err := svc.CreateAccount(context.Background(), constants.RoleDeptAdmin, 0, "newadmin", "Pass1234", constants.RoleSuperAdmin, 0)
	assertAppErr(t, err, 403, "AUTH_FORBIDDEN_ROLE")
}

func TestCreateAccount_WeakPassword_Returns422(t *testing.T) {
	repo := &mockUserRepo{}
	svc := newTestAuthService(repo, nil)
	_, err := svc.CreateAccount(context.Background(), constants.RoleSuperAdmin, 0, "newuser", "123", constants.RoleDoctor, 0)
	assertAppErr(t, err, 422, "AUTH_PASSWORD_WEAK")
}

func TestCreateAccount_HappyPath_ReturnsDTO(t *testing.T) {
	now := time.Now()
	created := &entity.User{ID: 10, Username: "newdoc", Role: constants.RoleDoctor, IsActive: true, CreatedAt: now}
	repo := &mockUserRepo{createUser: created, user: created}
	svc := newTestAuthService(repo, nil)
	dto, err := svc.CreateAccount(context.Background(), constants.RoleSuperAdmin, 0, "newdoc", "Pass1234", constants.RoleDoctor, 10)
	if err != nil {
		t.Fatalf("期望 nil，实际 %v", err)
	}
	if dto.ID != 10 || dto.Username != "newdoc" || dto.Role != constants.RoleDoctor {
		t.Errorf("DTO 字段不匹配: %+v", dto)
	}
}

func TestCreateAccount_DoctorWithoutDept_Returns422(t *testing.T) {
	repo := &mockUserRepo{}
	svc := newTestAuthService(repo, nil)
	_, err := svc.CreateAccount(context.Background(), constants.RoleSuperAdmin, 0, "newdoc", "Pass1234", constants.RoleDoctor, 0)
	assertAppErr(t, err, 422, "AUTH_DEPT_REQUIRED")
}

// ============================================================================
// SetAccountActive 测试
// ============================================================================

func TestSetAccountActive_SelfLock_Returns409(t *testing.T) {
	repo := &mockUserRepo{}
	svc := newTestAuthService(repo, nil)
	err := svc.SetAccountActive(context.Background(), 1, constants.RoleSuperAdmin, 0, 1, false)
	assertAppErr(t, err, 409, "AUTH_SELF_LOCK")
}

func TestSetAccountActive_TargetNotFound_Returns404(t *testing.T) {
	repo := &mockUserRepo{user: nil}
	svc := newTestAuthService(repo, nil)
	err := svc.SetAccountActive(context.Background(), 1, constants.RoleSuperAdmin, 0, 99, false)
	assertAppErr(t, err, 404, "AUTH_USER_NOT_FOUND")
}

func TestSetAccountActive_NonSuperAdminLocksAdmin_Returns403(t *testing.T) {
	repo := &mockUserRepo{user: &entity.User{ID: 2, Role: constants.RoleSuperAdmin, IsActive: true}}
	svc := newTestAuthService(repo, nil)
	err := svc.SetAccountActive(context.Background(), 1, constants.RoleDeptAdmin, 10, 2, false)
	assertAppErr(t, err, 403, "AUTH_FORBIDDEN_ROLE")
}

func TestSetAccountActive_DeptAdminCrossDept_Returns403(t *testing.T) {
	repo := &mockUserRepo{user: &entity.User{ID: 5, Role: constants.RoleDoctor, IsActive: true, PrimaryDeptID: 20}}
	svc := newTestAuthService(repo, nil)
	err := svc.SetAccountActive(context.Background(), 1, constants.RoleDeptAdmin, 10, 5, false)
	assertAppErr(t, err, 403, "AUTH_FORBIDDEN_DEPT")
}

func TestSetAccountActive_DeptAdminSameDept_Succeeds(t *testing.T) {
	repo := &mockUserRepo{user: &entity.User{ID: 5, Role: constants.RoleDoctor, IsActive: true, PrimaryDeptID: 10}}
	svc := newTestAuthService(repo, nil)
	err := svc.SetAccountActive(context.Background(), 1, constants.RoleDeptAdmin, 10, 5, false)
	if err != nil {
		t.Fatalf("期望 nil，实际 %v", err)
	}
}

func TestSetAccountActive_HappyPath_SetsActive(t *testing.T) {
	repo := &mockUserRepo{user: &entity.User{ID: 5, Role: constants.RolePatient, IsActive: true}}
	svc := newTestAuthService(repo, nil)
	err := svc.SetAccountActive(context.Background(), 1, constants.RoleSuperAdmin, 0, 5, false)
	if err != nil {
		t.Fatalf("期望 nil，实际 %v", err)
	}
	if repo.gotActiveID != 5 || repo.gotActive != false {
		t.Errorf("期望 SetActive(5, false)，实际 (%d, %v)", repo.gotActiveID, repo.gotActive)
	}
}

func TestSetAccountActive_RepoDown_PropagatesError(t *testing.T) {
	repo := &mockUserRepo{user: &entity.User{ID: 5, Role: constants.RolePatient, IsActive: true}, setActiveErr: errors.New("db down")}
	svc := newTestAuthService(repo, nil)
	err := svc.SetAccountActive(context.Background(), 1, constants.RoleSuperAdmin, 0, 5, false)
	if err == nil {
		t.Fatal("期望 error，实际 nil")
	}
}

// ============================================================================
// RestoreUser 测试
// ============================================================================

func TestRestoreUser_NonSuperAdmin_Returns403(t *testing.T) {
	repo := &mockUserRepo{}
	svc := newTestAuthService(repo, nil)
	_, err := svc.RestoreUser(context.Background(), 1, constants.RoleDeptAdmin, 2)
	assertAppErr(t, err, 403, "AUTH_FORBIDDEN_ROLE")
}

func TestRestoreUser_TargetNotFound_Returns404(t *testing.T) {
	repo := &mockUserRepo{user: nil}
	svc := newTestAuthService(repo, nil)
	_, err := svc.RestoreUser(context.Background(), 1, constants.RoleSuperAdmin, 99)
	assertAppErr(t, err, 404, "AUTH_USER_NOT_FOUND")
}

func TestRestoreUser_NotDeleted_Returns409(t *testing.T) {
	repo := &mockUserRepo{user: &entity.User{ID: 2, IsDeleted: false}}
	svc := newTestAuthService(repo, nil)
	_, err := svc.RestoreUser(context.Background(), 1, constants.RoleSuperAdmin, 2)
	assertAppErr(t, err, 409, "AUTH_NOT_DELETED")
}

func TestRestoreUser_HappyPath_RestoresAndReturnsDTO(t *testing.T) {
	now := time.Now()
	repo := &mockUserRepo{user: &entity.User{ID: 2, Username: "deleted", Role: constants.RoleDoctor, IsDeleted: true, IsActive: false, CreatedAt: now}}
	svc := newTestAuthService(repo, nil)
	dto, err := svc.RestoreUser(context.Background(), 1, constants.RoleSuperAdmin, 2)
	if err != nil {
		t.Fatalf("期望 nil，实际 %v", err)
	}
	if repo.gotRestoreID != 2 {
		t.Errorf("期望 Restore(2)，实际 %d", repo.gotRestoreID)
	}
	if dto.ID != 2 || dto.Username != "deleted" {
		t.Errorf("DTO 字段不匹配: %+v", dto)
	}
}

func TestRestoreUser_RepoDown_PropagatesError(t *testing.T) {
	repo := &mockUserRepo{user: &entity.User{ID: 2, IsDeleted: true}, restoreErr: errors.New("db down")}
	svc := newTestAuthService(repo, nil)
	_, err := svc.RestoreUser(context.Background(), 1, constants.RoleSuperAdmin, 2)
	if err == nil {
		t.Fatal("期望 error，实际 nil")
	}
}

// ============================================================================
// UpdateAccountRole 测试
// ============================================================================

func TestUpdateAccountRole_NonSuperAdmin_Returns403(t *testing.T) {
	repo := &mockUserRepo{}
	svc := newTestAuthService(repo, nil)
	_, err := svc.UpdateAccountRole(context.Background(), 1, constants.RoleDeptAdmin, 2, constants.RoleDoctor)
	assertAppErr(t, err, 403, "AUTH_FORBIDDEN_ROLE")
}

func TestUpdateAccountRole_InvalidRole_Returns400(t *testing.T) {
	repo := &mockUserRepo{}
	svc := newTestAuthService(repo, nil)
	_, err := svc.UpdateAccountRole(context.Background(), 1, constants.RoleSuperAdmin, 2, "INVALID")
	assertAppErr(t, err, 400, "AUTH_ROLE_INVALID")
}

func TestUpdateAccountRole_SelfRole_Returns409(t *testing.T) {
	repo := &mockUserRepo{}
	svc := newTestAuthService(repo, nil)
	_, err := svc.UpdateAccountRole(context.Background(), 1, constants.RoleSuperAdmin, 1, constants.RoleDoctor)
	assertAppErr(t, err, 409, "AUTH_SELF_ROLE")
}

func TestUpdateAccountRole_TargetNotFound_Returns404(t *testing.T) {
	repo := &mockUserRepo{user: nil}
	svc := newTestAuthService(repo, nil)
	_, err := svc.UpdateAccountRole(context.Background(), 1, constants.RoleSuperAdmin, 99, constants.RoleDoctor)
	assertAppErr(t, err, 404, "AUTH_USER_NOT_FOUND")
}

func TestUpdateAccountRole_HappyPath_UpdatesRole(t *testing.T) {
	now := time.Now()
	repo := &mockUserRepo{user: &entity.User{ID: 2, Username: "doc", Role: constants.RoleDoctor, IsActive: true, PrimaryDeptID: 10, CreatedAt: now}}
	svc := newTestAuthService(repo, nil)
	dto, err := svc.UpdateAccountRole(context.Background(), 1, constants.RoleSuperAdmin, 2, constants.RoleNurse)
	if err != nil {
		t.Fatalf("期望 nil，实际 %v", err)
	}
	if repo.gotRoleID != 2 || repo.gotRole != constants.RoleNurse {
		t.Errorf("期望 UpdateRole(2, NURSE)，实际 (%d, %s)", repo.gotRoleID, repo.gotRole)
	}
	if dto.ID != 2 || dto.Username != "doc" {
		t.Errorf("DTO 字段不匹配: %+v", dto)
	}
}

func TestUpdateAccountRole_RepoDown_PropagatesError(t *testing.T) {
	repo := &mockUserRepo{user: &entity.User{ID: 2, Role: constants.RoleDoctor, PrimaryDeptID: 10}, updateRoleErr: errors.New("db down")}
	svc := newTestAuthService(repo, nil)
	_, err := svc.UpdateAccountRole(context.Background(), 1, constants.RoleSuperAdmin, 2, constants.RoleNurse)
	if err == nil {
		t.Fatal("期望 error，实际 nil")
	}
}

// ============================================================================
// Refresh：会话版本（P1）
// ============================================================================

// TestRefresh_TokenVersionMismatch_RejectsOldRefresh P1：改密后 token_version 递增，
// 旧 refresh token 即使签名有效也必须被拒绝，不能继续轮换换取新令牌。
func TestRefresh_TokenVersionMismatch_RejectsOldRefresh(t *testing.T) {
	user := &entity.User{ID: 42, Role: constants.RoleDoctor, IsActive: true, TokenVersion: 1}
	svc, refresh := newRefreshTestService(t, user, 0) // 旧令牌签发时版本为 0
	_, _, err := svc.Refresh(context.Background(), refresh)
	assertAppErr(t, err, 401, "AUTH_INVALID_REFRESH")
}

// TestRefresh_TokenVersionMatch_Succeeds 确保版本校验未误伤正常轮换路径。
func TestRefresh_TokenVersionMatch_Succeeds(t *testing.T) {
	user := &entity.User{ID: 42, Role: constants.RoleDoctor, IsActive: true, TokenVersion: 3}
	svc, refresh := newRefreshTestService(t, user, 3)
	access, newRefresh, err := svc.Refresh(context.Background(), refresh)
	if err != nil {
		t.Fatalf("期望 nil，实际 %v", err)
	}
	if access == "" || newRefresh == "" {
		t.Error("期望签发新的 access/refresh token 对")
	}
}

// newRefreshTestService 构造带真实 TokenIssuer/Authenticator 的 AuthService，
// 并按 issueVersion 签发一枚 refresh token（模拟"改密前签发"的旧令牌）。
func newRefreshTestService(t *testing.T, user *entity.User, issueVersion int64) (svc *AuthService, refresh string) {
	t.Helper()
	jwtCfg := config.JWTConfig{
		Secret: "test-secret-at-least-32-bytes-long!!", Issuer: "test",
		AccessTTL: time.Minute, RefreshTTL: time.Hour,
	}
	issuer, err := NewTokenIssuer(jwtCfg)
	if err != nil {
		t.Fatalf("构造 TokenIssuer: %v", err)
	}
	auth, err := middleware.NewAuthenticator(jwtCfg, nil)
	if err != nil {
		t.Fatalf("构造 Authenticator: %v", err)
	}
	_, refresh, err = issuer.Issue(context.Background(), user.ID, user.Role, user.PrimaryDeptID, issueVersion)
	if err != nil {
		t.Fatalf("签发 refresh token: %v", err)
	}
	svc = &AuthService{
		repo:   &mockUserRepo{user: user},
		rdb:    newMockRedis(),
		issuer: issuer,
		auth:   auth,
		cfg:    testConfig(),
	}
	return svc, refresh
}

func newTestAuthService(repo *mockUserRepo, rdb *mockRedis) *AuthService {
	if rdb == nil {
		rdb = newMockRedis()
	}
	// ponytail: 直接构造 AuthService 字段——测试同包访问，跳过 TokenIssuer/Authenticator。
	return &AuthService{
		repo:   repo,
		rdb:    rdb,
		issuer: nil,
		auth:   nil,
		cfg:    testConfig(),
	}
}

func testConfig() *config.Config {
	return &config.Config{
		Argon2: config.Argon2Config{
			Memory:      64,
			Iterations:  1,
			Parallelism: 1,
			SaltLength:  8,
			KeyLength:   16,
		},
	}
}

func assertAppErr(t *testing.T, err error, wantHTTP int, wantCode string) {
	t.Helper()
	if err == nil {
		t.Fatalf("期望 AppError，实际 nil")
	}
	var appErr *apperrors.AppError
	if !errors.As(err, &appErr) {
		t.Fatalf("期望 *AppError，实际 %T: %v", err, err)
	}
	if appErr.HTTP != wantHTTP {
		t.Errorf("期望 HTTP=%d，实际 %d", wantHTTP, appErr.HTTP)
	}
	if appErr.Code != wantCode {
		t.Errorf("期望 Code=%s，实际 %s", wantCode, appErr.Code)
	}
}
