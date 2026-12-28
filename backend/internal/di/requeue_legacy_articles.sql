-- 旧版没有保存经审核的适用人群。已审核的空字符串与 NULL 不同。
-- 保留原文、版本、发布时间和所有快照，只有人工确认后才允许更新快照。
WITH requeued AS (
    UPDATE articles
    SET status = 'pending', updated_at = now()
    WHERE status = 'published' AND NOT is_deleted AND published_applicable_population IS NULL
    RETURNING id
)
INSERT INTO article_audit_logs (article_id, operator_id, action, from_status, to_status, reason)
SELECT id, 0, 'submit', 'published', 'pending', '旧版未留存适用人群审核快照，自动送回复审'
FROM requeued;
