package service

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"health-edu-rag/internal/domain/wiki/entity"
	"health-edu-rag/internal/domain/wiki/repository"
	"health-edu-rag/internal/shared/constants"
	apperrors "health-edu-rag/internal/shared/errors"
)

// ============ Submit ============

// SubmitForReview 提交审核（draft → pending，契约 §4.6）。
func (s *ArticleService) SubmitForReview(ctx context.Context, articleID int64, actor Actor) error {
	article, err := s.repo.GetByID(ctx, articleID)
	if err != nil {
		return translateArticleErr(err)
	}
	if err := assertCanManage(article, actor); err != nil {
		return err
	}
	if article.Status != constants.ArticleStatusDraft {
		return apperrors.Conflict("WIKI_INVALID_STATUS", "仅草稿文章可提交审核")
	}
	return s.tx.WithTx(ctx, func(ctx context.Context) error {
		if err := s.repo.UpdateStatus(ctx, articleID,
			constants.ArticleStatusDraft, constants.ArticleStatusPending,
			repository.StatusUpdateOpts{}); err != nil {
			return s.translateArticleStatusErr(ctx, articleID, err)
		}
		return s.audit.Create(ctx, &entity.ArticleAuditLog{
			ArticleID:  articleID,
			OperatorID: actor.UserID,
			Action:     entity.AuditActionSubmit,
			FromStatus: constants.ArticleStatusDraft,
			ToStatus:   constants.ArticleStatusPending,
			Summary:    auditSummary(article),
		})
	})
}

// ============ Delete ============

// Delete 软删除文章（契约 §4.7）。任意状态可删除；is_deleted=true。
// 仅作者本人或超管可删除（契约 §4.7 "非作者或非本科室" → 403；超管除外）。
// 删除后自动撤销该文章的所有 approved 引用。
func (s *ArticleService) Delete(ctx context.Context, articleID int64, actor Actor) error {
	article, err := s.repo.GetByID(ctx, articleID)
	if err != nil {
		return translateArticleErr(err)
	}
	if err := assertCanAuthorOrAdmin(article, actor); err != nil {
		return err
	}
	err = s.tx.WithTx(ctx, func(ctx context.Context) error {
		if err := s.repo.SoftDelete(ctx, articleID); err != nil {
			return translateArticleErr(err)
		}
		// 失效该文章的生效切片：避免软删除后 DB 残留 active 切片（数据卫生）。
		if s.chunks != nil {
			if _, dErr := s.chunks.DeactivateByArticle(ctx, articleID); dErr != nil {
				return fmt.Errorf("deactivate chunks on delete: %w", dErr)
			}
		}
		return s.audit.Create(ctx, &entity.ArticleAuditLog{
			ArticleID:  articleID,
			OperatorID: actor.UserID,
			Action:     entity.AuditActionDelete,
			FromStatus: article.Status,
			ToStatus:   constants.ArticleStatusDeleted,
			Summary:    auditSummary(article),
		})
	})
	if err != nil {
		return err
	}
	// 事务外：撤销该文章的所有 approved 引用（fire-and-forget，不阻断删除主流程）。
	s.revokeReferencesAfterArticleChange(ctx, articleID)
	return nil
}

// ============ Approve ============

// ApproveInput 审核通过输入。
type ApproveInput struct {
	ArticleID int64
	Note      string // 可选审核备注
	Actor     Actor
	// ExpectedVersion 审核者实际审阅到的版本号（必填，由前端从列表/详情带上）。
	// 条件更新：版本不一致（审核期间被作者改成新内容）返回 409，要求重新审阅——
	// 避免"管理员看过 A 后作者改成 B，旧页面仍能批准 B"（P1）。
	ExpectedVersion int
}

// reviewedArticle 确认审核人看到的仍是当前待审版本，写入时还要用相同版本做条件更新。
func (s *ArticleService) reviewedArticle(ctx context.Context, id int64,
	actor Actor, version int) (*entity.Article, error) {
	if version <= 0 {
		return nil, apperrors.Validation("WIKI_REVIEW_VERSION_REQUIRED", "缺少审阅版本号，请刷新后重新审阅")
	}
	article, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return nil, translateArticleErr(err)
	}
	if err := assertCanReview(article, actor); err != nil {
		return nil, err
	}
	if article.Status != constants.ArticleStatusPending {
		return nil, apperrors.Conflict("WIKI_INVALID_STATUS", "文章已不在待审核列表，请刷新")
	}
	if article.Version != version {
		return nil, apperrors.Conflict("WIKI_REVIEW_VERSION_CONFLICT", "文章内容已被修改，请刷新后重新审阅")
	}
	return article, nil
}

// Approve 审核通过（pending → published，契约 §4.8）。
// 管理员可自审（含自己的文章）；非本科室不可审核（超管除外）。
// 事务内写 outbox 记录 + 事务外直接入队向量化任务（快速路径），保证最终一致性。
// 审批绑定审阅版本：ExpectedVersion 与当前 version 不一致返回 409，要求重新审阅（P1）。
func (s *ArticleService) Approve(ctx context.Context, in ApproveInput) error {
	article, err := s.reviewedArticle(ctx, in.ArticleID, in.Actor, in.ExpectedVersion)
	if err != nil {
		return err
	}
	reviewerID := in.Actor.UserID
	err = s.tx.WithTx(ctx, func(ctx context.Context) error {
		if err := s.repo.UpdateStatus(ctx, in.ArticleID,
			constants.ArticleStatusPending, constants.ArticleStatusPublished,
			repository.StatusUpdateOpts{
				ReviewerID:         &reviewerID,
				ReviewComment:      strPtrOrNil(in.Note),
				SetPublishedAt:     true,
				ClearReviewOverdue: true,
				// 审批版本守卫：事务内再校验一次，覆盖"读取后、事务前"被编辑的窗口（P1）。
				ExpectedVersion: &in.ExpectedVersion,
			}); err != nil {
			return s.translateArticleStatusErr(ctx, in.ArticleID, err)
		}
		// 事务内写 outbox：保证向量化任务最终投递（即使事务外 Enqueue 失败，relay 兜底）。
		if s.outbox != nil {
			if oErr := s.outbox.Insert(ctx, in.ArticleID); oErr != nil {
				return fmt.Errorf("outbox insert on approve: %w", oErr)
			}
		}
		return s.audit.Create(ctx, &entity.ArticleAuditLog{
			ArticleID:  in.ArticleID,
			OperatorID: in.Actor.UserID,
			Action:     entity.AuditActionPublish,
			FromStatus: constants.ArticleStatusPending,
			ToStatus:   constants.ArticleStatusPublished,
			Summary:    auditSummary(article),
			Reason:     in.Note,
		})
	})
	if err != nil {
		return err
	}
	s.enqueuePublishedArticle(ctx, in.ArticleID)
	return nil
}

// 发布与恢复归档共用快速投递路径。任务已在事务内写入 outbox，投递失败由 relay 重试。
func (s *ArticleService) enqueuePublishedArticle(ctx context.Context, articleID int64) {
	if s.vector == nil {
		return
	}
	if err := s.vector.Enqueue(ctx, articleID); err != nil {
		slog.ErrorContext(ctx, "wiki: enqueue vectorize failed (outbox will retry)",
			"article_id", articleID, "err", err)
	}
}

// ============ Reject ============

// RejectInput 驳回输入。
type RejectInput struct {
	ExpectedVersion int
	ArticleID       int64
	Reason          string // 必填
	Actor           Actor
}

// Reject 驳回（pending → draft，契约 §4.9）。记录驳回原因。
func (s *ArticleService) Reject(ctx context.Context, in RejectInput) error {
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		return apperrors.Validation("WIKI_REASON_REQUIRED", "reason 不能为空")
	}
	article, err := s.reviewedArticle(ctx, in.ArticleID, in.Actor, in.ExpectedVersion)
	if err != nil {
		return err
	}
	reviewerID := in.Actor.UserID
	return s.tx.WithTx(ctx, func(ctx context.Context) error {
		if err := s.repo.UpdateStatus(ctx, in.ArticleID,
			constants.ArticleStatusPending, constants.ArticleStatusDraft,
			repository.StatusUpdateOpts{
				ExpectedVersion: &in.ExpectedVersion,
				ReviewerID:      &reviewerID,
				ReviewComment:   &reason,
			}); err != nil {
			return s.translateArticleStatusErr(ctx, in.ArticleID, err)
		}
		return s.audit.Create(ctx, &entity.ArticleAuditLog{
			ArticleID:  in.ArticleID,
			OperatorID: in.Actor.UserID,
			Action:     entity.AuditActionReject,
			FromStatus: constants.ArticleStatusPending,
			ToStatus:   constants.ArticleStatusDraft,
			Summary:    auditSummary(article),
			Reason:     reason,
		})
	})
}

// ============ Archive ============

// Archive 归档已发布文章（published → archived，REQ-WIKI-001）。
// 仅 published 状态可归档；归档后文章对公众不可见，但保留版本以便历史回看。
// 事务内：状态迁移 + 失效切片 + 审计日志（AuditActionArchive）。
// 归档后自动撤销该文章的所有 approved 引用。
func (s *ArticleService) Archive(ctx context.Context, articleID int64, actor Actor) error {
	article, err := s.repo.GetByID(ctx, articleID)
	if err != nil {
		return translateArticleErr(err)
	}
	if err := assertCanManage(article, actor); err != nil {
		return err
	}
	if article.Status != constants.ArticleStatusPublished {
		return apperrors.Conflict("WIKI_INVALID_STATUS", "仅已发布文章可归档")
	}
	err = s.tx.WithTx(ctx, func(ctx context.Context) error {
		if err := s.repo.UpdateStatus(ctx, articleID,
			constants.ArticleStatusPublished, constants.ArticleStatusArchived,
			repository.StatusUpdateOpts{}); err != nil {
			return s.translateArticleStatusErr(ctx, articleID, err)
		}
		// 失效该文章的生效切片：归档文章不应再被检索命中（数据卫生）。
		if s.chunks != nil {
			if _, dErr := s.chunks.DeactivateByArticle(ctx, articleID); dErr != nil {
				return fmt.Errorf("deactivate chunks on archive: %w", dErr)
			}
		}
		return s.audit.Create(ctx, &entity.ArticleAuditLog{
			ArticleID:  articleID,
			OperatorID: actor.UserID,
			Action:     entity.AuditActionArchive,
			FromStatus: constants.ArticleStatusPublished,
			ToStatus:   constants.ArticleStatusArchived,
			Summary:    auditSummary(article),
		})
	})
	if err != nil {
		return err
	}
	// 事务外：撤销该文章的所有 approved 引用（fire-and-forget，不阻断归档主流程）。
	s.revokeReferencesAfterArticleChange(ctx, articleID)
	return nil
}

// Unarchive 恢复归档文章。未留存适用人群快照的旧文须先复审，通过后再重建切片。
// 事务内：状态迁移 + outbox 记录 + 审计日志；事务外：直接入队向量化任务（快速路径）。
func (s *ArticleService) Unarchive(ctx context.Context, articleID int64, actor Actor) error {
	article, err := s.repo.GetByID(ctx, articleID)
	if err != nil {
		return translateArticleErr(err)
	}
	if !constants.IsAdmin(actor.Role) {
		return apperrors.Forbidden("WIKI_FORBIDDEN", "仅管理员可恢复归档文章")
	}
	// 数据隔离：科室管理员只能恢复本科室文章（超管不限）——
	// 否则跨科室恢复归档会让他人科室内容重新公开（与 Archive/Approve 的科室校验一致）。
	if actor.Role != constants.RoleSuperAdmin &&
		(article.DepartmentID == nil || *article.DepartmentID != actor.DeptID) {
		return apperrors.Forbidden("WIKI_DEPT_MISMATCH", "非本科室文章不可恢复")
	}
	if article.Status != constants.ArticleStatusArchived {
		return apperrors.Conflict("WIKI_INVALID_STATUS", "仅归档文章可恢复")
	}
	target := constants.ArticleStatusPublished
	if article.LegacySnapshot {
		target = constants.ArticleStatusPending
	}
	err = s.tx.WithTx(ctx, func(ctx context.Context) error {
		if err := s.repo.UpdateStatus(ctx, articleID,
			constants.ArticleStatusArchived, target,
			repository.StatusUpdateOpts{}); err != nil {
			return s.translateArticleStatusErr(ctx, articleID, err)
		}
		// 事务内写 outbox：保证向量化任务最终投递，重建切片。
		if target == constants.ArticleStatusPublished && s.outbox != nil {
			if oErr := s.outbox.Insert(ctx, articleID); oErr != nil {
				return fmt.Errorf("outbox insert on unarchive: %w", oErr)
			}
		}
		return s.audit.Create(ctx, &entity.ArticleAuditLog{
			ArticleID:  articleID,
			OperatorID: actor.UserID,
			Action:     entity.AuditActionUnarchive,
			FromStatus: constants.ArticleStatusArchived,
			ToStatus:   target,
			Summary:    auditSummary(article),
		})
	})
	if err != nil {
		return err
	}
	if target == constants.ArticleStatusPublished {
		s.enqueuePublishedArticle(ctx, articleID)
	}
	return nil
}
