package service

import (
	"context"
	"errors"
	"testing"

	"health-edu-rag/internal/domain/wiki/entity"
	"health-edu-rag/internal/shared/constants"
)

// ============================================================================
// Approve：审核通过应事务内写 outbox，保证向量化最终一致性
// ============================================================================

func TestArticleService_Approve_WritesOutboxInTx(t *testing.T) {
	deptID := int64(10)
	article := &entity.Article{
		ID:           42,
		Status:       constants.ArticleStatusPending,
		AuthorID:     1, // 作者
		DepartmentID: &deptID,
	}
	d := buildSvcWithOutbox(article)
	// 审核人不能是作者
	reviewer := Actor{UserID: 2, Role: constants.RoleDeptAdmin, DeptID: 10}

	if err := d.svc.Approve(context.Background(), ApproveInput{
		ArticleID:       42,
		Actor:           reviewer,
		ExpectedVersion: 1,
	}); err != nil {
		t.Fatalf("Approve 返回错误: %v", err)
	}
	if !d.tx.called {
		t.Error("期望 WithTx 被调用")
	}
	if d.audit.createCnt != 1 {
		t.Errorf("期望审计写入 1 条，实际 %d", d.audit.createCnt)
	}
	// 核心断言：事务内应写 outbox 记录，保证向量化最终投递。
	if d.outbox.insertCall != 1 {
		t.Fatalf("期望 outbox.Insert 调用 1 次，实际 %d", d.outbox.insertCall)
	}
	if d.outbox.insertID != 42 {
		t.Errorf("期望 outbox.Insert(42)，实际 %d", d.outbox.insertID)
	}
	// 事务外仍尝试直接 Enqueue（快速路径）。
	if d.vector.enqueueCnt != 1 {
		t.Errorf("期望 Enqueue 调用 1 次，实际 %d", d.vector.enqueueCnt)
	}
}

func TestArticleService_Approve_EnqueueFails_OutboxGuaranteesDelivery(t *testing.T) {
	deptID := int64(10)
	article := &entity.Article{
		ID:           42,
		Status:       constants.ArticleStatusPending,
		AuthorID:     1,
		DepartmentID: &deptID,
	}
	d := buildSvcWithOutbox(article)
	d.vector.err = errors.New("asynq down") // 模拟入队失败
	reviewer := Actor{UserID: 2, Role: constants.RoleDeptAdmin, DeptID: 10}

	err := d.svc.Approve(context.Background(), ApproveInput{
		ArticleID:       42,
		Actor:           reviewer,
		ExpectedVersion: 1,
	})
	// 入队失败不应导致 Approve 失败——outbox 兜底。
	if err != nil {
		t.Fatalf("Approve 不应因入队失败而返回错误: %v", err)
	}
	// outbox 记录已写入事务内，relay 会兜底投递。
	if d.outbox.insertCall != 1 {
		t.Fatalf("期望 outbox.Insert 调用 1 次（入队失败时 outbox 兜底），实际 %d", d.outbox.insertCall)
	}
}

// ============================================================================
// Outbox Insert 失败应导致事务回滚
// ============================================================================

func TestArticleService_Approve_OutboxInsertFails_RollsBack(t *testing.T) {
	deptID := int64(10)
	article := &entity.Article{
		ID:           42,
		Status:       constants.ArticleStatusPending,
		AuthorID:     1,
		DepartmentID: &deptID,
	}
	d := buildSvcWithOutbox(article)
	d.outbox.insertErr = errors.New("outbox db error")
	reviewer := Actor{UserID: 2, Role: constants.RoleDeptAdmin, DeptID: 10}

	err := d.svc.Approve(context.Background(), ApproveInput{
		ArticleID:       42,
		Actor:           reviewer,
		ExpectedVersion: 1,
	})
	if err == nil {
		t.Fatal("期望 Approve 返回错误（outbox 写入失败应中断事务）")
	}
}

// ============================================================================
// 审核权限规则：仅管理员可审核，管理员可自审
// ============================================================================

func TestArticleService_Approve_SuperAdmin_CanReviewOwnArticle(t *testing.T) {
	deptID := int64(10)
	article := &entity.Article{
		ID:           42,
		Status:       constants.ArticleStatusPending,
		AuthorID:     1, // 作者与审核人相同
		DepartmentID: &deptID,
	}
	d := buildSvcWithOutbox(article)
	actor := Actor{UserID: 1, Role: constants.RoleSuperAdmin, DeptID: 10}

	if err := d.svc.Approve(context.Background(), ApproveInput{ArticleID: 42, Actor: actor, ExpectedVersion: 1}); err != nil {
		t.Fatalf("超级管理员应可审核自己的文章，实际错误: %v", err)
	}
}

func TestArticleService_Approve_SuperAdmin_CanReviewAnyDept(t *testing.T) {
	otherDept := int64(99)
	article := &entity.Article{
		ID:           42,
		Status:       constants.ArticleStatusPending,
		AuthorID:     2,
		DepartmentID: &otherDept, // 不同科室
	}
	d := buildSvcWithOutbox(article)
	actor := Actor{UserID: 1, Role: constants.RoleSuperAdmin, DeptID: 10}

	if err := d.svc.Approve(context.Background(), ApproveInput{ArticleID: 42, Actor: actor, ExpectedVersion: 1}); err != nil {
		t.Fatalf("超级管理员应可审核任意科室文章，实际错误: %v", err)
	}
}

func TestArticleService_Approve_DeptAdmin_CanReviewOwnArticle(t *testing.T) {
	deptID := int64(10)
	article := &entity.Article{
		ID:           42,
		Status:       constants.ArticleStatusPending,
		AuthorID:     1, // 作者与审核人相同
		DepartmentID: &deptID,
	}
	d := buildSvcWithOutbox(article)
	actor := Actor{UserID: 1, Role: constants.RoleDeptAdmin, DeptID: 10}

	if err := d.svc.Approve(context.Background(), ApproveInput{ArticleID: 42, Actor: actor, ExpectedVersion: 1}); err != nil {
		t.Fatalf("科室管理员应可审核自己的文章，实际错误: %v", err)
	}
}

func TestArticleService_Approve_DeptAdmin_CanReviewSameDept(t *testing.T) {
	deptID := int64(10)
	article := &entity.Article{
		ID:           42,
		Status:       constants.ArticleStatusPending,
		AuthorID:     2,
		DepartmentID: &deptID,
	}
	d := buildSvcWithOutbox(article)
	actor := Actor{UserID: 1, Role: constants.RoleDeptAdmin, DeptID: 10}

	if err := d.svc.Approve(context.Background(), ApproveInput{ArticleID: 42, Actor: actor, ExpectedVersion: 1}); err != nil {
		t.Fatalf("科室管理员应可审核本科室文章，实际错误: %v", err)
	}
}

func TestArticleService_Approve_DeptAdmin_CannotReviewOtherDept(t *testing.T) {
	otherDept := int64(99)
	article := &entity.Article{
		ID:           42,
		Status:       constants.ArticleStatusPending,
		AuthorID:     2,
		DepartmentID: &otherDept,
	}
	d := buildSvcWithOutbox(article)
	actor := Actor{UserID: 1, Role: constants.RoleDeptAdmin, DeptID: 10}

	err := d.svc.Approve(context.Background(), ApproveInput{ArticleID: 42, Actor: actor, ExpectedVersion: 1})
	if err == nil {
		t.Fatal("科室管理员不应审核其他科室文章")
	}
}

func TestArticleService_Approve_DoctorCannotReview(t *testing.T) {
	deptID := int64(10)
	article := &entity.Article{
		ID:           42,
		Status:       constants.ArticleStatusPending,
		AuthorID:     2,
		DepartmentID: &deptID,
	}
	d := buildSvcWithOutbox(article)
	actor := Actor{UserID: 1, Role: constants.RoleDoctor, DeptID: 10}

	err := d.svc.Approve(context.Background(), ApproveInput{ArticleID: 42, Actor: actor, ExpectedVersion: 1})
	if err == nil {
		t.Fatal("非管理员不应审核文章")
	}
}

// TestArticleService_Approve_ClearsReviewOverdue P2：重新审核通过必须清除复审逾期标记，
// 否则高风险逾期文章即使重新发布仍被检索层排除（患者/患者端无法命中）。
func TestArticleService_Approve_ClearsReviewOverdue(t *testing.T) {
	deptID := int64(10)
	article := &entity.Article{
		ID:            42,
		Status:        constants.ArticleStatusPending,
		AuthorID:      1,
		DepartmentID:  &deptID,
		ReviewOverdue: true,
	}
	d := buildSvcWithOutbox(article)
	reviewer := Actor{UserID: 2, Role: constants.RoleDeptAdmin, DeptID: 10}

	if err := d.svc.Approve(context.Background(), ApproveInput{ArticleID: 42, Actor: reviewer, ExpectedVersion: 1}); err != nil {
		t.Fatalf("Approve 返回错误: %v", err)
	}
	if !d.repo.updateStatusOpts.ClearReviewOverdue {
		t.Error("审核通过时应清除 review_overdue 标记（P2）")
	}
}

// TestArticleService_Approve_VersionMismatch_Returns409 P1：审核者审阅版本与当前版本不一致
// （审阅期间被作者改成新内容）必须拒绝，要求重新审阅，不得批准未审阅的版本。
func TestArticleService_Approve_VersionMismatch_Returns409(t *testing.T) {
	deptID := int64(10)
	article := &entity.Article{
		ID:           42,
		Status:       constants.ArticleStatusPending,
		Version:      2, // 审阅后又被编辑，版本已升到 2
		AuthorID:     1,
		DepartmentID: &deptID,
	}
	d := buildSvcWithOutbox(article)
	reviewer := Actor{UserID: 2, Role: constants.RoleDeptAdmin, DeptID: 10}

	err := d.svc.Approve(context.Background(), ApproveInput{
		ArticleID:       42,
		Actor:           reviewer,
		ExpectedVersion: 1, // 审阅者看到的是 v1
	})
	if err == nil {
		t.Fatal("版本不一致时应拒绝审批")
	}
	assertAppErrCode(t, err, "WIKI_REVIEW_VERSION_CONFLICT")
	if d.outbox.insertCall != 0 || d.vector.enqueueCnt != 0 {
		t.Errorf("版本冲突时不得发布/入队：outbox=%d enqueue=%d", d.outbox.insertCall, d.vector.enqueueCnt)
	}
}

// TestArticleService_Approve_MissingVersion_Returns422 缺少审阅版本号时必须拒绝（强制客户端带版本）。
func TestArticleService_Approve_MissingVersion_Returns422(t *testing.T) {
	deptID := int64(10)
	article := &entity.Article{
		ID: 42, Status: constants.ArticleStatusPending, AuthorID: 1, DepartmentID: &deptID,
	}
	d := buildSvcWithOutbox(article)
	reviewer := Actor{UserID: 2, Role: constants.RoleDeptAdmin, DeptID: 10}

	err := d.svc.Approve(context.Background(), ApproveInput{ArticleID: 42, Actor: reviewer})
	if err == nil {
		t.Fatal("缺少审阅版本时应拒绝")
	}
	assertAppErrCode(t, err, "WIKI_REVIEW_VERSION_REQUIRED")
}

// TestArticleService_PendingEditThenApprove_StaleVersionRejected P1 端到端：
// 待审核（pending）期间作者改了正文（版本递增），管理员基于旧版本审批必须被拒——
// 否则"pending 编辑不递增版本"会让审批的版本校验形同虚设，旧审批仍能批准未审阅的新内容。
func TestArticleService_PendingEditThenApprove_StaleVersionRejected(t *testing.T) {
	deptID := int64(10)
	article := &entity.Article{
		ID:           42,
		Status:       constants.ArticleStatusPending,
		Version:      1, // 管理员审阅的是 v1
		AuthorID:     1,
		DepartmentID: &deptID,
		Content:      "旧正文",
		ContentHash:  "old_hash",
	}
	d := buildSvcWithOutbox(article)
	author := Actor{UserID: 1, Role: constants.RoleDoctor, DeptID: 10}

	// 作者在 pending 期间修改正文 → 版本应递增到 2。
	newContent := "新正文（未审阅）"
	dto, err := d.svc.Update(context.Background(), UpdateInput{
		Content:   &newContent,
		ArticleID: 42,
		Actor:     author,
	})
	if err != nil {
		t.Fatalf("Update 返回错误: %v", err)
	}
	if dto.Version != 2 {
		t.Fatalf("pending 内容变更后版本 = %d，期望 2（须递增）", dto.Version)
	}
	if dto.Status != constants.ArticleStatusPending {
		t.Fatalf("pending 内容变更后状态 = %q，期望仍为 pending", dto.Status)
	}

	// 管理员仍基于审阅时的 v1 审批 → 必须 409，不得批准未审阅的新正文。
	reviewer := Actor{UserID: 2, Role: constants.RoleDeptAdmin, DeptID: 10}
	err = d.svc.Approve(context.Background(), ApproveInput{
		ArticleID:       42,
		Actor:           reviewer,
		ExpectedVersion: 1,
	})
	if err == nil {
		t.Fatal("待审核期间内容已变更，旧版本审批必须被拒绝")
	}
	assertAppErrCode(t, err, "WIKI_REVIEW_VERSION_CONFLICT")
	// 不得发布/入队（未审阅内容不得进入知识库）。
	if d.outbox.insertCall != 0 || d.vector.enqueueCnt != 0 {
		t.Errorf("版本冲突时不得发布/入队：outbox=%d enqueue=%d", d.outbox.insertCall, d.vector.enqueueCnt)
	}
}

func TestArticleService_Reject_SuperAdmin_CanRejectOwnArticle(t *testing.T) {
	deptID := int64(10)
	article := &entity.Article{
		ID:           42,
		Version:      3,
		Status:       constants.ArticleStatusPending,
		AuthorID:     1,
		DepartmentID: &deptID,
	}
	d := buildSvcWithOutbox(article)
	actor := Actor{UserID: 1, Role: constants.RoleSuperAdmin, DeptID: 10}

	if err := d.svc.Reject(context.Background(), RejectInput{ExpectedVersion: 3, ArticleID: 42, Reason: "不合规", Actor: actor}); err != nil {
		t.Fatalf("超级管理员应可驳回自己的文章，实际错误: %v", err)
	}
	if version := d.repo.updateStatusOpts.ExpectedVersion; version == nil || *version != 3 {
		t.Fatal("驳回写入必须限定已读取的版本")
	}
}

func TestArticleService_Reject_RequiresReviewedVersion(t *testing.T) {
	for _, tc := range []struct {
		version int
		code    string
	}{
		{0, "WIKI_REVIEW_VERSION_REQUIRED"},
		{-1, "WIKI_REVIEW_VERSION_REQUIRED"},
		{2, "WIKI_REVIEW_VERSION_CONFLICT"},
	} {
		article := &entity.Article{ID: 42, Version: 3, Status: constants.ArticleStatusPending, AuthorID: 1}
		svc, _, audit, _, tx := buildSvc(article)
		err := svc.Reject(context.Background(), RejectInput{
			ArticleID: 42, Reason: "补充来源", ExpectedVersion: tc.version, Actor: Actor{UserID: 2, Role: constants.RoleSuperAdmin},
		})
		assertAppErrCode(t, err, tc.code)
		if tx.called || audit.createCnt != 0 {
			t.Fatalf("版本 %d 不应进入事务或写入日志", tc.version)
		}
	}
}

func TestArticleService_Reject_ConcurrentEdit(t *testing.T) {
	article := &entity.Article{ID: 42, Version: 3, Status: constants.ArticleStatusPending, AuthorID: 1}
	svc, _, audit, _, tx := buildSvc(article)
	tx.beforeTx = func() { article.Version++ }
	err := svc.Reject(context.Background(), RejectInput{
		ExpectedVersion: 3, ArticleID: article.ID, Reason: "需要修改", Actor: Actor{UserID: 2, Role: constants.RoleSuperAdmin},
	})
	assertAppErrCode(t, err, "WIKI_INVALID_STATUS")
	if article.Status != constants.ArticleStatusPending || audit.createCnt != 0 {
		t.Fatal("并发改稿时不得退回新稿或写入驳回日志")
	}
}

func TestArticleService_Reject_DoctorCannotReject(t *testing.T) {
	deptID := int64(10)
	article := &entity.Article{
		ID:           42,
		Status:       constants.ArticleStatusPending,
		AuthorID:     2,
		DepartmentID: &deptID,
	}
	d := buildSvcWithOutbox(article)
	actor := Actor{UserID: 1, Role: constants.RoleDoctor, DeptID: 10}

	err := d.svc.Reject(context.Background(), RejectInput{ExpectedVersion: 3, ArticleID: 42, Reason: "不合规", Actor: actor})
	if err == nil {
		t.Fatal("非管理员不应驳回文章")
	}
}
