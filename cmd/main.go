package main

import (
	"context"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	sq "github.com/Masterminds/squirrel"
	swaggo "github.com/gofiber/contrib/v3/swaggo"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/cors"
	"github.com/gofiber/fiber/v3/middleware/static"
	_ "github.com/itzLilix/sessionzero-session-service/docs"
	"github.com/itzLilix/sessionzero-session-service/internal/config"
	"github.com/itzLilix/sessionzero-session-service/internal/handlers"
	"github.com/itzLilix/sessionzero-session-service/internal/handlers/chatws"
	"github.com/itzLilix/sessionzero-session-service/internal/infrastructure"
	"github.com/itzLilix/sessionzero-session-service/internal/middleware"
	"github.com/itzLilix/sessionzero-session-service/internal/usecase"
	"github.com/itzLilix/sessionzero-shared/images"
	"github.com/itzLilix/sessionzero-shared/jwt"
	"github.com/joho/godotenv"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

const (
	// How long an uploaded file waits to be sent.
	unsentFileLifetime  = 24 * time.Hour
	fileCleanupInterval = time.Hour
)

// @title          Session Zero Session Service
// @version        1.0
// @description    Session, game system, campaign and character API for Session Zero
// @host           localhost:3001
// @BasePath       /
// @securityDefinitions.apikey  CookieAuth
// @in             cookie
// @name           access_token
func main() {
	log.Logger = zerolog.New(zerolog.ConsoleWriter{Out: os.Stdout, TimeFormat: time.RFC3339}).
		With().Timestamp().Logger()

	// Optional: in containers the variables come from the environment itself.
	if err := godotenv.Load(); err != nil {
		log.Warn().Err(err).Msg(".env file not loaded, using environment variables")
	}

	cfg := config.Load()
	psql := sq.StatementBuilder.PlaceholderFormat(sq.Dollar)

	bodyLimit := int(cfg.MaxUploadSize) + 1024*1024
	app := fiber.New(fiber.Config{
		// Fiber's 4 MB default is below MaxUploadSize; the extra megabyte leaves
		// room for the multipart envelope.
		BodyLimit: bodyLimit,
		// Lets chat files go straight to disk instead of memory.
		StreamRequestBody: true,
	})
	app.Use(cors.New(cors.Config{
		AllowOrigins:     []string{"http://localhost:5173"},
		AllowCredentials: true,
		AllowHeaders:     []string{"Content-Type"},
	}))
	app.Use(middleware.Logger(log.Logger))
	app.Use(middleware.Recover(log.Logger))
	app.Use(middleware.BodyLimit(bodyLimit, handlers.IsFileUpload))

	// Only the pictures are public. Next to them are the attachments, which are
	// served by the chat handler to those who can read the chat.
	app.Get("/uploads/chats/*", static.New(filepath.Join(cfg.UploadDir, "chats")))
	if cfg.Env != config.ProdEnv {
   		app.Get("/swagger/*", swaggo.HandlerDefault)
	}

	conn, err := infrastructure.Connect(cfg.DatabaseURL, int32(cfg.MinPoolSize), int32(cfg.MaxPoolSize))
	if err != nil {
		log.Fatal().Err(err).Msg("failed to connect to database")
	}
	log.Info().Msg("successfully connected to database")
	defer conn.Close()

	err = infrastructure.RunMigrations(cfg.MigrateURL)
	if err != nil {
		log.Fatal().Err(err).Msg("failed to run migrations")
	}
	log.Info().Msg("migrations ran successfully")

	tokenParser := jwt.NewParser([]byte(cfg.JWTSecret))
	rbacMiddleware := middleware.NewRBACMiddleware(tokenParser, log.Logger)

	gameSystemsRepo := infrastructure.NewGameSystemsRepository(conn, psql)
	sessionRepo := infrastructure.NewSessionRepository(conn, psql)
	campaignRepo := infrastructure.NewCampaignRepository(conn, psql)
	chatRepo := infrastructure.NewChatRepository(conn, psql)
	profileClient := infrastructure.NewHTTPProfileClient(cfg.ProfileServiceURL, cfg.InternalToken, cfg.ProfileServiceTimeout)
	imageUploader := images.NewLocalImageUploader(cfg.UploadDir, cfg.PublicBaseURL, cfg.MaxUploadSize)
	fileStorage := infrastructure.NewLocalFileStorage(filepath.Join(cfg.UploadDir, "attachments"), cfg.MaxFileSize)
	txManager := infrastructure.NewTxManager(conn)

	hub := chatws.NewHub(log.Logger)
	go hub.Run()
	chatEvents := usecase.NewChatEvents(chatRepo, profileClient, hub)

	gameSystemsUsecase := usecase.NewGameSystemsUsecase(gameSystemsRepo)
	sessionUsecase := usecase.NewSessionUsecase(sessionRepo, campaignRepo, chatRepo, profileClient, profileClient, txManager, chatEvents)
	campaignUsecase := usecase.NewCampaignUsecase(campaignRepo, sessionRepo, chatRepo, txManager, chatEvents)
	characterUsecase := usecase.NewCharacterUsecase()
	chatUsecase := usecase.NewChatUsecase(chatRepo, sessionRepo, profileClient, imageUploader, fileStorage, txManager)

	v1 := app.Group("/v1")

	chatws.RegisterRoutes(v1, hub, chatUsecase, rbacMiddleware)

	handlers.NewChatHandler(chatUsecase, rbacMiddleware, log.Logger, hub).RegisterRoutes(v1)
	handlers.NewGameSystemsHandler(gameSystemsUsecase, log.Logger, rbacMiddleware).RegisterRoutes(v1)
	handlers.NewSessionHandler(sessionUsecase, chatUsecase, rbacMiddleware, log.Logger, hub).RegisterRoutes(v1)
	handlers.NewCampaignHandler(campaignUsecase, chatUsecase, rbacMiddleware, log.Logger, hub).RegisterRoutes(v1)
	handlers.NewCharacterHandler(characterUsecase, rbacMiddleware, log.Logger).RegisterRoutes(v1)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		ticker := time.NewTicker(fileCleanupInterval)
		defer ticker.Stop()
		for {
			deleted, err := chatUsecase.DeleteAbandonedFiles(ctx, time.Now().Add(-unsentFileLifetime))
			if err != nil {
				log.Error().Err(err).Msg("chat file cleanup failed")
			}
			if deleted > 0 {
				log.Info().Int("deleted", deleted).Msg("abandoned chat files deleted")
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()

	go func() {
		if err := app.Listen(":" + cfg.ServerPort); err != nil {
			log.Fatal().Err(err).Msg("server stopped")
		}
	}()

	<-ctx.Done()

	log.Info().Msg("shutdown signal received, draining connections")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	if err := app.ShutdownWithContext(shutdownCtx); err != nil {
		log.Error().Err(err).Msg("graceful shutdown failed")
	}
}