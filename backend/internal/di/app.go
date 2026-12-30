// Package di 手写依赖注入（替代 google/wire）。
// NewApp 顺序构造所有基础设施 + 5 个域的 handler/service/repository。
package di

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"time"

	"health-edu-rag/internal/adapter"
	"health-edu-rag/internal/config"
	"health-edu-rag/internal/domain/auth/handler"
	authrepo "health-edu-rag/internal/domain/auth/repository"
	authservice "health-edu-rag/internal/domain/auth/service"
	basehandler "health-edu-rag/internal/domain/base/handler"
	baserepo "health-edu-rag/internal/domain/base/repository"
	baseservice "health-edu-rag/internal/domain/base/service"
	chathandler "health-edu-rag/internal/domain/chat/handler"
	chatrepo "health-edu-rag/internal/domain/chat/repository"
	chatservice "health-edu-rag/internal/domain/chat/service"
	confighandler "health-edu-rag/internal/domain/config/handler"
	configrepo "health-edu-rag/internal/domain/config/repository"
	configservice "health-edu-rag/internal/domain/config/service"
	wikihandler "health-edu-rag/internal/domain/wiki/handler"
	wikirepo "health-edu-rag/internal/domain/wiki/repository"
	wikiservice "health-edu-rag/internal/domain/wiki/service"
	"health-edu-rag/internal/middleware"
	"health-edu-rag/internal/platform/asynq"
	"health-edu-rag/internal/platform/llm"
	"health-edu-rag/internal/platform/logger"
	"health-edu-rag/internal/platform/postgres"
	"health-edu-rag/internal/platform/redis"
	"health-edu-rag/internal/shared/rag"

	asynqlib "github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5/pgxpool"
	goredis "github.com/redis/go-redis/v9"
)

// App 完整应用容器，持有所有基础设施和域 handler。
type App struct {
	Infra         *Infrastructure
	Auth          *handler.AuthHandler
	Base          *basehandler.DepartmentHandler
	Notifications *basehandler.NotificationHandler
	Wiki          *wikihandler.Router
	Chat          *chathandler.Router
	Config        *confighandler.ConfigHandler
}

// Infrastructure 基础设施容器。
// LLM 客户端不在此处——worker 不使用 LLM，但共享 NewInfrastructure 装配流程（R8-Config-3 修复）。
// LLM 客户端由 NewApp 单独创建，仅供 chat 域使用。
type Infrastructure struct {
	Pool        *pgxpool.Pool
	Redis       *goredis.Client
	AsynqClient *asynqlib.Client
	TxMgr       *postgres.TxManager
	Locker      *redis.Locker
	Auth        *middleware.Authenticator
	RateLimiter *middleware.RateLimiter
	Logger      *slog.Logger
	Cfg         *config.Config
}

// NewInfrastructure 装配基础设施。
// 任意后续步骤失败时通过 infra.Close() 关闭已创建的资源（pool/redis/asynq），
// 避免连接泄漏。success=true 时由返回的 Infrastructure 接管生命周期。
// LLM 客户端不在此处创建——worker 共享此装配流程但不需要 LLM，避免强迫 worker 配置 LLM_API_KEY。
func NewInfrastructure(ctx context.Context, cfg *config.Config) (*Infrastructure, error) {
	log := logger.New("logs")

	pool, err := postgres.NewPool(ctx, cfg.Postgres)
	if err != nil {
		return nil, fmt.Errorf("init postgres: %w", err)
	}
	infra := &Infrastructure{Pool: pool}
	success := false
	defer func() {
		if !success {
			infra.Close()
		}
	}()

	infra.Redis = redis.NewClient(cfg.Redis)
	infra.AsynqClient = asynq.NewClient(cfg.Redis)
	infra.TxMgr = postgres.NewTxManager(pool)
	infra.Locker = redis.NewLocker(infra.Redis)
	infra.RateLimiter = middleware.NewRateLimiter(infra.Redis, cfg.Server.TrustedProxies)

	auth, err := middleware.NewAuthenticator(
		cfg.JWT, adapter.NewAuthSessionStore(authrepo.NewUserRepo(pool)))
	if err != nil {
		return nil, fmt.Errorf("init jwt auth: %w", err)
	}
	infra.Auth = auth
	infra.Logger = log
	infra.Cfg = cfg

	success = true
	return infra, nil
}

// Close 释放基础设施资源。
func (i *Infrastructure) Close() {
	if i.Pool != nil {
		i.Pool.Close()
	}
	if i.Redis != nil {
		_ = i.Redis.Close()
	}
	if i.AsynqClient != nil {
		_ = i.AsynqClient.Close()
	}
}

// NewApp 装配完整应用：基础设施 + 5 个域。
func NewApp(ctx context.Context, cfg *config.Config) (*App, error) {
	infra, err := NewInfrastructure(ctx, cfg)
	if err != nil {
		return nil, err
	}
	// 任意后续步骤失败时关闭已创建的基础设施资源（连接池/Redis/asynq），
	// 避免进程残留或重启时连接泄漏。success=true 时由调用方（main 的 defer app.Infra.Close()）接管。
	success := false
	defer func() {
		if !success {
			infra.Close()
		}
	}()

	// ========== base 域 ==========
	deptRepo := baserepo.NewDepartmentRepo(infra.Pool)
	deptSvc := baseservice.NewDepartmentService(deptRepo, infra.TxMgr, cfg.Chat.DefaultDeptID)
	deptHandler := basehandler.NewDepartmentHandler(deptSvc, infra.Auth)

	notifRepo := baserepo.NewNotificationRepo(infra.Pool)
	notifSvc := baseservice.NewNotificationService(notifRepo)
	notifHandler := basehandler.NewNotificationHandler(notifSvc, infra.Auth)

	// ========== auth 域 ==========
	userRepo := authrepo.NewUserRepo(infra.Pool)
	inviteRepo := authrepo.NewInviteRepo(infra.Pool)
	tokenIssuer, err := authservice.NewTokenIssuer(cfg.JWT)
	if err != nil {
		return nil, fmt.Errorf("init token issuer: %w", err)
	}
	authSvc := authservice.NewAuthService(userRepo, inviteRepo, tokenIssuer, infra.Auth, infra.Redis, cfg)
	authHandler := handler.NewAuthHandler(authSvc)

	// ========== config 域 ==========
	configH, configSvc, aesKey, err := buildConfigDomain(infra, cfg)
	if err != nil {
		return nil, err
	}

	// 启动即加载 RAG 配置：触发"阈值过高会导致有知识也答不出"的告警（GetRAGConfig 内置），
	// 并预热配置缓存。加载失败不阻断启动（chat 侧有默认值兜底），仅告警。
	if _, rErr := configSvc.GetRAGConfig(ctx); rErr != nil {
		slog.Warn("init app: load rag config failed, chat will fall back to defaults", "err", rErr)
	}

	// ========== wiki 域 ==========
	chunkRepo := wikirepo.NewChunkRepo(infra.Pool)
	wikiRouter := buildWikiRouter(infra, cfg, deptRepo, userRepo, chunkRepo)

	// ========== chat 域 ==========
	chatRouter, err := buildChatRouter(
		ctx, infra, cfg.LLM, cfg.Chat, aesKey, deptRepo, configSvc, chunkRepo,
	)
	if err != nil {
		return nil, err
	}

	success = true
	return &App{
		Infra:         infra,
		Auth:          authHandler,
		Base:          deptHandler,
		Notifications: notifHandler,
		Wiki:          wikiRouter,
		Chat:          chatRouter,
		Config:        configH,
	}, nil
}

// buildConfigDomain 装配 config 域：7 个 repository + ConfigService + ConfigHandler。
// 返回 AES-GCM 字段级加密 key（供 chat 域加载 LLM 客户端时解密 API Key）。
func buildConfigDomain(
	infra *Infrastructure, cfg *config.Config,
) (*confighandler.ConfigHandler, *configservice.ConfigService, []byte, error) {
	// AES-GCM 字段级加密 key（API Key 等）：从 Security.EncryptionKey 派生 SHA-256。
	// 必须显式配置——空 key 会派生出可预测的 sha256("")，等于无加密。
	if cfg.Security.EncryptionKey == "" {
		return nil, nil, nil, fmt.Errorf(
			"security.encryption_key must be set (env: HEALTH_EDU_RAG_SECURITY_ENCRYPTION_KEY)")
	}
	aesKey := sha256.Sum256([]byte(cfg.Security.EncryptionKey))

	configSvc := NewConfigService(infra, aesKey[:], cfg.LLM)
	return confighandler.NewConfigHandler(configSvc), configSvc, aesKey[:], nil
}

// NewConfigService 装配 config 域服务（server 与 worker 共用，避免两处依赖清单漂移）。
func NewConfigService(infra *Infrastructure, aesKey []byte, llmCfg config.LLMConfig) *configservice.ConfigService {
	aiProviderRepo := configrepo.NewAIProviderRepo(infra.Pool)
	sensitiveWordRepo := configrepo.NewSensitiveWordRepo(infra.Pool)
	safetyRuleRepo := configrepo.NewSafetyRuleRepo(infra.Pool)
	ragConfigRepo := configrepo.NewRAGConfigRepo(infra.Pool)
	promptTemplateRepo := configrepo.NewPromptTemplateRepo(infra.Pool)
	safetyMessageRepo := configrepo.NewSafetyMessageRepo(infra.Pool)
	brandConfigRepo := configrepo.NewBrandConfigRepo(infra.Pool)
	configAuditLogRepo := configrepo.NewConfigAuditLogRepo(infra.Pool)

	var configCache *redis.Cache
	if infra.Redis != nil {
		configCache = redis.NewCache(infra.Redis)
	}
	return configservice.NewConfigServiceWithLLM(
		aiProviderRepo, sensitiveWordRepo, safetyRuleRepo,
		ragConfigRepo, promptTemplateRepo, safetyMessageRepo,
		brandConfigRepo, configrepo.NewHomeQuestionRepo(infra.Pool), configAuditLogRepo, infra.TxMgr,
		aesKey, configCache, llmCfg, wikirepo.NewArticleRepo(infra.Pool),
	)
}

func buildWikiRouter(
	infra *Infrastructure,
	cfg *config.Config,
	deptRepo *baserepo.DepartmentRepo,
	userRepo *authrepo.UserRepo,
	chunkRepo *wikirepo.ChunkRepo,
) *wikihandler.Router {
	articleRepo := wikirepo.NewArticleRepo(infra.Pool)
	referenceRepo := wikirepo.NewReferenceRepo(infra.Pool)
	auditLogRepo := wikirepo.NewAuditLogRepo(infra.Pool)
	outboxRepo := wikirepo.NewOutboxRepo(infra.Pool)
	vectorizeEnqueuer := adapter.NewAsynqVectorizeEnqueuer(infra.AsynqClient)
	deptLookup := adapter.NewBaseDepartmentLookup(deptRepo)
	applicantRoleResolver := adapter.NewAuthApplicantRoleResolver(userRepo)
	referenceSvc := wikiservice.NewReferenceService(
		referenceRepo, articleRepo, deptLookup, auditLogRepo, applicantRoleResolver, infra.TxMgr,
	)
	articleSvc := wikiservice.NewArticleService(
		articleRepo, auditLogRepo, chunkRepo, infra.TxMgr, vectorizeEnqueuer, outboxRepo, referenceSvc,
	)
	return wikihandler.NewRouter(
		wikihandler.NewPublicHandler(articleSvc),
		wikihandler.NewStaffArticleHandler(articleSvc),
		wikihandler.NewReferenceHandler(referenceSvc, articleSvc),
		wikihandler.NewUploadHandler(cfg.Upload.Dir, cfg.Upload.MaxSizeMB),
		infra.Auth,
	)
}

func buildChatRouter(
	ctx context.Context,
	infra *Infrastructure,
	llmCfg config.LLMConfig,
	chatCfg config.ChatConfig,
	aesKey []byte,
	deptRepo *baserepo.DepartmentRepo,
	configSvc *configservice.ConfigService,
	chunkRepo *wikirepo.ChunkRepo,
) (*chathandler.Router, error) {
	conversationRepo := chatrepo.NewConversationRepo(infra.Pool)
	messageRepo := chatrepo.NewMessageRepo(infra.Pool)
	crisisRepo := chatrepo.NewCrisisRepo(infra.Pool)
	deptResolver := adapter.NewBaseDepartmentResolver(deptRepo, chatCfg.DefaultDeptID)
	safetyRuleProvider := adapter.NewConfigSafetyRuleProvider(configSvc)
	promptProvider := adapter.NewConfigSystemPromptProvider(configSvc)

	// 可热切换的 LLM 客户端容器
	swappable := adapter.BuildSwappableClients()
	if err := adapter.ReloadAndSwap(ctx, swappable, infra.Pool, aesKey, llmCfg); err != nil {
		return nil, fmt.Errorf("load llm clients: %w", err)
	}

	// 订阅 Redis 频道，配置变更时自动热切换
	startLLMReloadSubscriber(ctx, infra, swappable, llmCfg, aesKey)

	// 注入 SwappableClient（实现 llm.Streamer/Embedder/Reranker/JSONCompleter 接口）
	llmClient := swappable.Chat
	embedClient := swappable.Embed
	rerankClient := swappable.Rerank

	inputSafety := rag.NewDefaultInputSafetyFilter(safetyRuleProvider)
	outputSafety := rag.NewDefaultOutputSafetyFilter(safetyRuleProvider)
	// 专项安全审查、会话理解、生成后语义审核：均通过 swappable.Chat 调用（原子取当前 client），
	// 管理员切换模型后自动跟随，无需重启；启动未配置时按"审查不可用"降级（不会放行为安全）。
	safetyReviewer := adapter.NewLLMSafetyReviewer(llmClient)
	assessor := adapter.NewLLMAssessor(llmClient)
	outputReviewer := adapter.NewLLMOutputReviewer(llmClient)
	ragConfigProvider := adapter.NewConfigRAGConfigProvider(configSvc)
	knowledgeSearcher := wikiservice.NewSearchService(
		chunkRepo, embedClient, rerankClient, ragConfigProvider,
	)
	crisisNotifier := adapter.NewAsynqCrisisNotifier(infra.AsynqClient)
	// 匿名会话瞬态上下文环（Redis List，12h TTL 自动过期，无需清理任务）。
	ring := redis.NewRingStore(infra.Redis)
	// 请求幂等登记（request_id → 本轮）：Redis 不可用时置 nil，chat 域降级为不幂等。
	var turnRegistry chatservice.TurnRegistry
	if infra.Redis != nil {
		turnRegistry = redis.NewTurnRegistry(infra.Redis)
	}
	chatSvc := chatservice.NewChatSendService(
		deptResolver, inputSafety, outputSafety, safetyReviewer, assessor, outputReviewer, knowledgeSearcher,
		llmClient,
		conversationRepo, messageRepo, crisisRepo, crisisNotifier,
		infra.Locker, infra.TxMgr, ring, turnRegistry, promptProvider,
		configSvc.GenerationTokenBudget, chatCfg.ClarificationEnabled,
	)
	convSvc := chatservice.NewConversationService(chunkRepo, conversationRepo, messageRepo)
	crisisSvc := chatservice.NewCrisisService(crisisRepo)
	return chathandler.NewRouter(
		infra.Auth,
		infra.RateLimiter,
		infra.Cfg.RateLimit,
		chathandler.NewStreamHandler(chatSvc),
		chathandler.NewConversationHandler(convSvc),
		chathandler.NewCrisisHandler(crisisSvc),
	), nil
}

// startLLMReloadSubscriber 订阅 Redis 频道，收到 AI Provider 变更通知后重新加载 LLM 客户端并热切换。
// 当 ctx 取消时自动退出。Redis 不可用时静默跳过（仅影响热切换时效性）。
func startLLMReloadSubscriber(
	ctx context.Context,
	infra *Infrastructure,
	sc *llm.SwappableClients,
	llmCfg config.LLMConfig,
	aesKey []byte,
) {
	if infra.Redis == nil {
		slog.Warn("llm: redis not available, hot-reload subscriber not started")
		return
	}
	channel := configservice.LLMReloadChannel()
	sub := infra.Redis.Subscribe(ctx, channel)
	// 热重载超时：DB 查询 + LLM 客户端构造应在 30s 内完成。
	const reloadTimeout = 30 * time.Second
	go func() {
		defer func() { _ = sub.Close() }()
		slog.Info("llm: hot-reload subscriber started", "channel", channel)
		ch := sub.Channel()
		for {
			select {
			case <-ctx.Done():
				slog.Info("llm: hot-reload subscriber stopped")
				return
			case msg, ok := <-ch:
				if !ok {
					slog.Warn("llm: hot-reload subscriber channel closed")
					return
				}
				slog.Info("llm: received reload notification", "channel", msg.Channel)
				// 用订阅 ctx（收到关闭信号即取消），而非 Background，避免 goroutine 泄漏并跟随服务生命周期。
				reloadCtx, cancel := context.WithTimeout(ctx, reloadTimeout)
				if err := adapter.ReloadAndSwap(reloadCtx, sc, infra.Pool, aesKey, llmCfg); err != nil {
					slog.Error("llm: hot-reload failed", "err", err)
				}
				cancel()
			}
		}
	}()
}
