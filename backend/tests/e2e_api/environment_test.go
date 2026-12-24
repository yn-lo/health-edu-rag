//go:build e2e

package e2e_api_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"health-edu-rag/internal/config"
	"health-edu-rag/internal/di"
	"health-edu-rag/internal/platform/crypto"
)

var (
	apiURL, modelURL string
	e2ePool          *pgxpool.Pool
)

func TestMain(m *testing.M) {
	code, err := runLocal(m)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(code)
}

// SCHEMA_TEST_DSN 仅用于创建、销毁本次随机空库。禁止在原库应用 schema 或写入测试账号。
func runLocal(m *testing.M) (code int, err error) {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	u, err := url.Parse(os.Getenv("SCHEMA_TEST_DSN"))
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		return 1, errors.New("本地接口测试需要显式 SCHEMA_TEST_DSN (PostgreSQL URL，需 CREATEDB)")
	}
	adminURL := u.String()
	name := "e2e_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	u.Path = "/" + name
	dsn := u.String()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || cfg.Database != name {
		return 1, errors.New("SCHEMA_TEST_DSN 不允许覆盖测试库名")
	}
	admin, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		return 1, err
	}
	defer func() { err = errors.Join(err, admin.Close(context.WithoutCancel(ctx))) }()
	if _, err = admin.Exec(ctx, "CREATE DATABASE "+name+" TEMPLATE template0"); err != nil {
		return 1, err
	}
	defer func() {
		cleanup, stopCleanup := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer stopCleanup()
		_, dropErr := admin.Exec(cleanup, "DROP DATABASE "+name+" WITH (FORCE)")
		err = errors.Join(err, dropErr)
	}()
	check, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return 1, err
	}
	var actual string
	err = check.QueryRow(ctx, "SELECT current_database()").Scan(&actual)
	if err = errors.Join(err, check.Close(ctx)); err != nil {
		return 1, err
	}
	if actual != name {
		return 1, errors.New("当前连接未指向本次创建的测试库")
	}
	if err = di.ApplySchema(ctx, dsn, "development", "Pass1234"); err != nil {
		return 1, err
	}

	dir, err := os.MkdirTemp("", "rag-e2e-")
	if err != nil {
		return 1, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	socket := filepath.Join(dir, "redis.sock")
	cmd := exec.Command("redis-server", "--port", "0", "--unixsocket", socket, "--save", "", "--appendonly", "no")
	cmd.Dir = dir
	cmd.Stderr = os.Stderr
	if err = cmd.Start(); err != nil {
		return 1, err
	}
	defer func() {
		err = errors.Join(err, cmd.Process.Signal(os.Interrupt), cmd.Wait())
	}()
	probe := redis.NewClient(&redis.Options{Addr: socket})
	defer func() { err = errors.Join(err, probe.Close()) }()
	ready, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	for probe.Ping(ready).Err() != nil {
		if ready.Err() != nil {
			return 1, fmt.Errorf("隔离 Redis 启动失败: %w", ready.Err())
		}
		time.Sleep(20 * time.Millisecond)
	}

	model := httptest.NewServer(http.HandlerFunc(localModel))
	defer model.Close()
	modelURL = model.URL + "/v1"
	appCtx, stopApp := context.WithCancel(ctx)
	defer stopApp()
	app, err := di.NewApp(appCtx, &config.Config{
		Env:       "development",
		Postgres:  config.PostgresConfig{DSN: dsn, MaxConns: 10, MaxConnLifetime: time.Hour},
		Redis:     config.RedisConfig{Addr: socket},
		JWT:       config.JWTConfig{Secret: uuid.NewString(), Issuer: "local-test", AccessTTL: time.Hour, RefreshTTL: 2 * time.Hour},
		Security:  config.SecurityConfig{EncryptionKey: strings.ReplaceAll(uuid.NewString(), "-", "")},
		Argon2:    config.DefaultArgon2(),
		Upload:    config.UploadConfig{Dir: dir, MaxSizeMB: 5},
		RateLimit: config.RateLimitConfig{AuthLogin: 200, AuthRefresh: 20, AuthRegister: 20, ChatStream: 100, ChatStreamAnon: 20, ChatStreamAnonGlobal: 100},
		LLM:       config.LLMConfig{BaseURL: modelURL, APIKey: "local", ChatModel: "local-test", EmbeddingModel: "local-test", Timeout: 5 * time.Second},
	})
	if err != nil {
		return 1, err
	}
	defer app.Infra.Close()
	e2ePool = app.Infra.Pool
	hash, err := crypto.HashPassword("Pass1234", config.DefaultArgon2())
	if err != nil {
		return 1, err
	}
	_, err = e2ePool.Exec(ctx, `WITH inserted AS (
   INSERT INTO users(username,role,password_hash,is_active) VALUES
     ('admin1','DEPT_ADMIN',$1,true),('doctor1','DOCTOR',$1,true),
     ('testpatient','PATIENT',$1,true),('e2e_admin2','DEPT_ADMIN',$1,true),
     ('e2e_doctor2','DOCTOR',$1,true)
   RETURNING id,username)
 INSERT INTO user_departments(user_id,department_id,is_primary)
 SELECT id, CASE WHEN username IN ('admin1','doctor1') THEN 1 ELSE 2 END,true FROM inserted`, hash)
	if err != nil {
		return 1, err
	}
	server := httptest.NewServer(di.NewHTTPHandler(app))
	defer server.Close()
	apiURL = server.URL
	code = m.Run()
	stopApp()
	return code, ctx.Err()
}
