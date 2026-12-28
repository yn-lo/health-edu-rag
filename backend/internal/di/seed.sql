-- ============================================================================
-- seed.sql — 数据库种子数据的单一事实来源（幂等）
-- ----------------------------------------------------------------------------
-- 由应用启动时（internal/di.ApplySchema）按内容哈希幂等应用：
--   · 哈希未变化 → 跳过；变化 → 重跑（本文件所有 INSERT 均用 ON CONFLICT 守卫）。
--
-- 提示：文件级哈希幂等 + ON CONFLICT 双保险，确保任何环境反复执行不产生重复数据。
-- ============================================================================

-- ============================================================================
-- 初始化默认超级管理员账号
-- ----------------------------------------------------------------------------
-- 密码来源：环境变量 HEALTH_EDU_RAG_SEED_ADMIN_PASSWORD（明文），启动时由后端用
-- argon2id 现算哈希注入下方 {{{{ADMIN_PASSWORD_HASH}}}} 占位符，哈希/明文均不写入仓库。
-- 未配置该变量时占位符替换为空串，SELECT ... WHERE 守卫使本条不插入 → 生产数据库保持干净。
--
-- 注意：占位符替换发生在 ApplySchema 读取本文件后（见 schema.go renderSeed）。
-- ============================================================================

INSERT INTO users (username, role, password_hash)
SELECT 'admin', 'SUPER_ADMIN', '{{ADMIN_PASSWORD_HASH}}'
WHERE '{{ADMIN_PASSWORD_HASH}}' <> ''
ON CONFLICT (username) DO NOTHING;

-- 首次初始化首页推荐问题，重跑不覆盖管理员设置。
INSERT INTO home_question_configs (department_id, items) VALUES (NULL, '[
    {"text":"怎么查预约记录？","icon":"calendar","enabled":true},
    {"text":"复诊要带什么？","icon":"clipboard","enabled":true},
    {"text":"在哪里看检验报告？","icon":"report","enabled":true}
]') ON CONFLICT (department_id) DO NOTHING;
