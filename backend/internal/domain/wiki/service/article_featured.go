package service

import (
	"context"
	"fmt"

	"health-edu-rag/internal/domain/wiki/entity"
	"health-edu-rag/internal/shared/constants"
	apperrors "health-edu-rag/internal/shared/errors"
)

func (s *ArticleService) ListFeatured(
	ctx context.Context, departmentID *int64, limit int,
) ([]ArticleListItemDTO, error) {
	list, err := s.repo.ListFeatured(ctx, departmentID, limit)
	if err != nil {
		return nil, fmt.Errorf("list featured: %w", err)
	}
	dtos := make([]ArticleListItemDTO, 0, len(list))
	for _, a := range list {
		dtos = append(dtos, toListItemDTO(a))
	}
	return dtos, nil
}

// SetFeaturedRank 设置文章置顶顺序：0 = 取消置顶，>0 = 置顶且数值为科室内顺序（1 最靠前），不限数量。
func (s *ArticleService) SetFeaturedRank(ctx context.Context, articleID int64, rank int, actor Actor) error {
	if rank < 0 {
		return apperrors.Validation("WIKI_INVALID_FEATURED_RANK", "置顶顺序必须为非负整数")
	}
	return s.tx.WithTx(ctx, func(ctx context.Context) error {
		a, err := s.repo.GetByID(ctx, articleID)
		if err != nil {
			return translateArticleErr(err)
		}
		if err := assertCanFeature(a, actor); err != nil {
			return err
		}
		if a.Status != constants.ArticleStatusPublished {
			return apperrors.Conflict("WIKI_FEATURED_NOT_PUBLISHED", "仅已发布文章可置顶")
		}
		if err := s.repo.SetFeaturedRank(ctx, articleID, rank); err != nil {
			return translateArticleErr(err)
		}
		return s.audit.Create(ctx, &entity.ArticleAuditLog{
			ArticleID:  articleID,
			OperatorID: actor.UserID,
			Action:     entity.AuditActionFeature,
			FromStatus: a.Status,
			ToStatus:   a.Status,
			Summary:    fmt.Sprintf("置顶顺序：%d", rank),
		})
	})
}

// MoveFeatured 在同科室置顶序列内上移/下移一篇文章（顺序仅对本科室患者列表生效）。
// 到两端时幂等成功，不报错。
func (s *ArticleService) MoveFeatured(ctx context.Context, articleID int64, direction string, actor Actor) error {
	if direction != "up" && direction != "down" {
		return apperrors.Validation("WIKI_INVALID_FEATURED_DIRECTION", "direction 必须为 up 或 down")
	}
	return s.tx.WithTx(ctx, func(ctx context.Context) error {
		a, err := s.repo.GetByID(ctx, articleID)
		if err != nil {
			return translateArticleErr(err)
		}
		if err := assertCanFeature(a, actor); err != nil {
			return err
		}
		neighbor, err := s.featuredNeighbor(ctx, a, direction)
		if err != nil {
			return err
		}
		if neighbor == nil {
			return nil
		}
		if err := s.swapFeaturedRank(ctx, a, neighbor); err != nil {
			return err
		}
		return s.audit.Create(ctx, &entity.ArticleAuditLog{
			ArticleID:  articleID,
			OperatorID: actor.UserID,
			Action:     entity.AuditActionFeature,
			FromStatus: a.Status,
			ToStatus:   a.Status,
			Summary:    "置顶排序：" + direction,
		})
	})
}

// featuredNeighbor 定位同科室置顶序列中的相邻文章；已在端点时返回 nil（幂等成功）。
func (s *ArticleService) featuredNeighbor(
	ctx context.Context, a *entity.Article, direction string,
) (*entity.FeaturedRankEntry, error) {
	if a.FeaturedRank <= 0 || a.DepartmentID == nil {
		return nil, apperrors.Conflict("WIKI_FEATURED_NOT_PINNED", "文章未置顶，无法调整顺序")
	}
	entries, err := s.repo.ListFeaturedRanksByDept(ctx, *a.DepartmentID)
	if err != nil {
		return nil, err
	}
	idx := -1
	for i, e := range entries {
		if e.ArticleID == a.ID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil, apperrors.Conflict("WIKI_FEATURED_NOT_PINNED", "文章未置顶，无法调整顺序")
	}
	neighborIdx := idx - 1
	if direction == "down" {
		neighborIdx = idx + 1
	}
	if neighborIdx < 0 || neighborIdx >= len(entries) {
		return nil, nil
	}
	neighbor := entries[neighborIdx]
	return &neighbor, nil
}

// swapFeaturedRank 三步交换：先腾出当前位，再让相邻项占位，最后回填当前项，
// 避免 uq_articles_featured_rank 在中间态冲突（唯一索引不可延迟）。
func (s *ArticleService) swapFeaturedRank(
	ctx context.Context, a *entity.Article, neighbor *entity.FeaturedRankEntry,
) error {
	if err := s.repo.SetFeaturedRank(ctx, a.ID, 0); err != nil {
		return translateArticleErr(err)
	}
	if err := s.repo.SetFeaturedRank(ctx, neighbor.ArticleID, a.FeaturedRank); err != nil {
		return translateArticleErr(err)
	}
	return translateArticleErr(s.repo.SetFeaturedRank(ctx, a.ID, neighbor.Rank))
}
