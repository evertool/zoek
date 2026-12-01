package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lk/zoek/backend/internal/config"
	"github.com/lk/zoek/backend/internal/handler"
	"github.com/lk/zoek/backend/internal/logger"
	"github.com/lk/zoek/backend/internal/middleware"
	"github.com/lk/zoek/backend/internal/store"
	"github.com/lk/zoek/backend/internal/ws"
	"github.com/lk/zoek/backend/pkg/wechat"
)

func main() {
	// Parse flags
	configPath := flag.String("config", "", "path to YAML config file (default: use built-in defaults + env)")
	flag.Parse()

	// Load configuration
	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "加载配置失败: %v\n", err)
		os.Exit(1)
	}

	// Initialize logger
	log, err := logger.New(cfg.Log.Level, cfg.Log.Encoding, cfg.Log.Output)
	if err != nil {
		fmt.Fprintf(os.Stderr, "初始化日志失败: %v\n", err)
		os.Exit(1)
	}
	defer log.Sync()

	log.Info("zoek 后端服务启动",
		logger.String("mode", cfg.Server.Mode),
		logger.String("port", cfg.Server.Port),
		logger.String("db_driver", cfg.Database.Driver),
		logger.String("db_dsn", cfg.Database.DSNString()),
		logger.String("log_level", cfg.Log.Level),
	)

	// Database
	s, err := store.NewFromConfig(cfg.Database.Driver, cfg.Database.DSNString(), cfg.Database.LogLevel, log)
	if err != nil {
		log.Fatal("数据库连接失败", logger.ErrorField(err))
	}
	defer s.Close()

	if err := s.AutoMigrate(); err != nil {
		log.Fatal("数据库迁移失败", logger.ErrorField(err))
	}

	// Expire old forming games and adjustments on startup
	if removed, err := s.ExpireOldFormingGames(); err != nil {
		log.Warn("清理过期牌桌失败", logger.ErrorField(err))
	} else if removed > 0 {
		log.Info("清理过期牌桌完成", logger.String("removed", fmt.Sprintf("%d", removed)))
	}
	if err := s.ExpireOldAdjustments(); err != nil {
		log.Warn("清理过期调整失败", logger.ErrorField(err))
	}
	// 无流水的终态僵尸台（旧数据：已取消/已散台/已失效但一笔账都没有）启动即清
	if purged, err := s.PurgeLedgerlessTerminalGames(); err != nil {
		log.Warn("清理无流水牌局失败", logger.ErrorField(err))
	} else if purged > 0 {
		log.Info("清理无流水牌局完成", logger.String("purged", fmt.Sprintf("%d", purged)))
	}

	// 5 小时超时处理：每 10 分钟扫描一次（废弃空台删除 / 有记账的自动散台结算）
	go func() {
		ticker := time.NewTicker(10 * time.Minute)
		defer ticker.Stop()
		for range ticker.C {
			settled, cleaned, err := s.AutoExpireStaleGames()
			if err != nil {
				log.Warn("5 小时超时扫描失败", logger.ErrorField(err))
			} else if settled > 0 || cleaned > 0 {
				log.Info("5 小时超时处理完成", logger.String("settled", fmt.Sprintf("%d", settled)), logger.String("cleaned", fmt.Sprintf("%d", cleaned)))
			}
			// 兜底：无流水的终态僵尸台（正常路径已即时删除，这里防漏网）
			if purged, pErr := s.PurgeLedgerlessTerminalGames(); pErr != nil {
				log.Warn("清理无流水牌局失败", logger.ErrorField(pErr))
			} else if purged > 0 {
				log.Info("清理无流水牌局完成", logger.String("purged", fmt.Sprintf("%d", purged)))
			}
		}
	}()

	// JWT
	jwtManager := middleware.NewJWTManager(cfg.JWT.Secret, cfg.JWT.TokenExpiry)

	// Gin
	gin.SetMode(cfg.Server.Mode)
	r := gin.New()
	r.Use(middleware.RequestID())
	r.Use(middleware.Logging(log))
	r.Use(middleware.ErrorHandler(log))
	r.Use(middleware.CORS(cfg.CORS.AllowOrigins))

	// Serve uploaded files (avatars)
	r.Static("/uploads", "./uploads")

	// Health check
	r.GET("/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"status":     "ok",
			"request_id": middleware.GetRequestID(c),
		})
	})

	// WeChat
	wxClient := wechat.NewClient(cfg.Wechat.AppID, cfg.Wechat.AppSecret)

	// Handlers
	authHandler := handler.NewAuthHandler(s, jwtManager, wxClient)
	gameHandler := handler.NewGameHandler(s, jwtManager, wxClient)
	roundHandler := handler.NewRoundHandler(s)
	adjHandler := handler.NewAdjustmentHandler(s)
	swapHandler := handler.NewSwapHandler(s)
	settlementHandler := handler.NewSettlementHandler(s)
	rankHandler := handler.NewRankHandler(s)
	leaderboardHandler := handler.NewLeaderboardHandler(s)
	ttsHandler := handler.NewTTSHandler(cfg)
	propHandler := handler.NewPropHandler(s)
	wsHandler := handler.NewWSHandler(s, jwtManager, ws.Default)

	// API v1
	v1 := r.Group("/api/v1")
	{
		// Public: login
		v1.POST("/auth/login", authHandler.Login)

		// Authenticated
		auth := v1.Group("")
		auth.Use(jwtManager.Auth())
		// 房间内写操作成功后向长连接广播 "game" 刷新信号（轮询替代）
		auth.Use(middleware.RoomSyncBroadcast())
		{
			// User
			auth.GET("/user/profile", authHandler.GetProfile)
			auth.PUT("/user/profile", authHandler.UpdateProfile)
			auth.POST("/user/avatar", authHandler.UploadAvatar)

			// Games
			auth.POST("/games", gameHandler.CreateGame)
			auth.GET("/games/active", gameHandler.GetActiveGames)
			auth.GET("/games/history", gameHandler.GetHistoryGames)
			auth.GET("/games/:game_id", gameHandler.GetGame)
			auth.POST("/games/join", gameHandler.JoinGame)
			auth.POST("/games/:game_id/start", gameHandler.StartGame)
			auth.POST("/games/:game_id/cancel", gameHandler.CancelGame)
			auth.POST("/games/:game_id/end", gameHandler.EndGame)
			auth.GET("/games/:game_id/qrcode", gameHandler.GetGameQRCode)
			auth.POST("/games/:game_id/hide", gameHandler.HideGame)
			auth.POST("/games/:game_id/swap_seat", gameHandler.SwapSeat)

			// 离座（房间页长按座位）：自己退出 / 台主移除雀友
			auth.POST("/games/:game_id/leave", gameHandler.LeaveGame)
			auth.POST("/games/:game_id/kick", gameHandler.KickPlayer)

			// 换位申请（长按他人座位，需对方确认）
			auth.POST("/games/:game_id/swap_requests", swapHandler.CreateSwapRequest)
			auth.GET("/games/:game_id/swap_requests/pending", swapHandler.GetPendingSwapRequest)
			auth.POST("/games/:game_id/swap_requests/:id/:action", swapHandler.ResolveSwapRequest)

			// Rounds
			auth.POST("/games/:game_id/rounds", roundHandler.CreateNextRound)
			auth.GET("/games/:game_id/rounds/current", roundHandler.GetCurrentRound)
			auth.PUT("/games/:game_id/rounds/:round_id/submission", roundHandler.SubmitScore)
			auth.POST("/games/:game_id/rounds/:round_id/lock", roundHandler.LockRound)
			auth.POST("/games/:game_id/rounds/:round_id/next", roundHandler.CreateNextRound)
			auth.GET("/games/:game_id/rounds/:round_id", roundHandler.GetRoundDetail)
			auth.POST("/games/:game_id/rounds/ding_lock", roundHandler.DingLockRound)

			// Adjustments
			// 给分（转分）：一律直接生效；锁局模式下本局未锁定前允许发起人撤回误转分
			auth.POST("/games/:game_id/rounds/:round_id/adjustments", adjHandler.CreateAdjustment)
			auth.GET("/games/:game_id/adjustments", adjHandler.ListAdjustments)
			auth.POST("/games/:game_id/adjustments/:adjustment_id/revoke", adjHandler.RevokeAdjustment)
			// 给分抽屉配置（标签+预设分值），端上缓存 24h
			auth.GET("/adjustments/config", adjHandler.GetAdjustmentConfig)

			// Settlement and History
			auth.GET("/games/:game_id/settlement", settlementHandler.GetSettlement)
			auth.GET("/games/:game_id/history", settlementHandler.GetHistoryDetail)

			// Rank（排位段位）
			auth.GET("/rank/me", rankHandler.GetMyRank)

			// 雀友榜和个人数据
			auth.GET("/leaderboard", leaderboardHandler.GetLeaderboard)
			auth.GET("/user/stats", leaderboardHandler.GetUserStats)
			auth.GET("/user/badges", leaderboardHandler.GetUserBadges)

			// TTS（粤语报分音频，需配置 tts 密钥；未配置返回 TTS_NOT_CONFIGURED）
			auth.GET("/tts", ttsHandler.GetTTS)

			// 席位互动道具（fx 动画同步；kick 仅双方可见，其余全桌）
			auth.POST("/games/:game_id/props", propHandler.CreateProp)
			auth.GET("/games/:game_id/props", propHandler.ListProps)
		}

		// WebSocket 房间长连接（token 走 query，自行鉴权）
		v1.GET("/ws", wsHandler.ServeWS)
	}

	// HTTP Server with graceful shutdown
	addr := fmt.Sprintf(":%s", cfg.Server.Port)
	srv := &http.Server{
		Addr:    addr,
		Handler: r,
	}

	// Start server in goroutine
	go func() {
		log.Info("HTTP 服务监听", logger.String("addr", addr))
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatal("服务启动失败", logger.ErrorField(err))
		}
	}()

	// Wait for interrupt signal
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	sig := <-quit
	log.Info("收到关闭信号", logger.String("signal", sig.String()))

	// Graceful shutdown with timeout
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(cfg.Server.ShutdownTimeout)*time.Second)
	defer cancel()

	if err := srv.Shutdown(ctx); err != nil {
		log.Error("服务关闭失败", logger.ErrorField(err))
	}

	log.Info("zoek 后端服务已关闭")
}
