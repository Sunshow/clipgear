package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"clipgear/internal/server/admin"
	"clipgear/internal/server/api"
	"clipgear/internal/server/auth"
	"clipgear/internal/server/config"
	"clipgear/internal/server/hub"
	"clipgear/internal/server/repo"
	"clipgear/internal/server/s3store"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "clipgear-server error: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) error {
	subcmd := "serve"
	rest := args
	if len(args) > 0 {
		subcmd = args[0]
		rest = args[1:]
	}

	switch subcmd {
	case "serve":
		return runServe(ctx, getenv, stderr)
	case "admin":
		cfg, err := config.ParseAdminConfig(getenv)
		if err != nil {
			return err
		}
		dbCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		pgRepo, err := repo.NewPostgresRepo(dbCtx, cfg.DatabaseURL)
		cancel()
		if err != nil {
			return err
		}
		defer func() { _ = pgRepo.Close() }()

		svc := admin.NewService(pgRepo, auth.NewPasswordHasher(), cfg.DefaultUserQuotaBytes)
		return runAdminCLI(ctx, svc, rest, stdout)
	case "-h", "--help", "help":
		printUsage(stdout)
		return nil
	default:
		printUsage(stderr)
		return fmt.Errorf("unknown command %q", subcmd)
	}
}

func runServe(ctx context.Context, getenv func(string) string, logOut io.Writer) error {
	logger := slog.New(slog.NewTextHandler(logOut, nil))
	slog.SetDefault(logger)

	cfg, err := config.ParseServeConfig(getenv)
	if err != nil {
		return err
	}

	startupCtx, startupCancel := context.WithTimeout(ctx, 20*time.Second)
	pgRepo, err := repo.NewPostgresRepo(startupCtx, cfg.DatabaseURL)
	if err != nil {
		startupCancel()
		return err
	}
	defer func() { _ = pgRepo.Close() }()

	var objStore s3store.ObjectStore
	if cfg.StorageDriver == config.StorageDriverLocal {
		objStore, err = s3store.NewLocalFSStore(s3store.LocalFSConfig{
			RootDir:        cfg.LocalStorageDir,
			SigningSecret:  cfg.JWTSecret,
			PublicBaseURL:  cfg.PublicBaseURL,
			MaxUploadBytes: cfg.MaxSingleBlobBytes + 4096,
		})
	} else {
		objStore, err = s3store.NewMinioStore(s3store.MinioConfig{
			Endpoint:       cfg.S3Endpoint,
			PublicEndpoint: cfg.S3PublicEndpoint,
			Region:         cfg.S3Region,
			Bucket:         cfg.S3Bucket,
			AccessKey:      cfg.S3AccessKey,
			SecretKey:      cfg.S3SecretKey,
			UseSSL:         cfg.S3UseSSL,
			PathStyle:      cfg.S3PathStyle,
		})
	}
	if err != nil {
		startupCancel()
		return err
	}
	if err := objStore.EnsureBucket(startupCtx); err != nil {
		startupCancel()
		return err
	}
	startupCancel()

	authMgr, err := auth.NewManager(cfg.JWTSecret)
	if err != nil {
		return err
	}
	wsHub := hub.NewHub()
	defer wsHub.Close()

	apiSrv := api.NewServer(cfg, pgRepo, objStore, authMgr, wsHub)
	defer func() { _ = apiSrv.Close() }()
	apiSrv.StartBackgroundWorkers(ctx)

	httpSrv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           apiSrv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("clipgear-server listening",
			"addr", cfg.ListenAddr,
			"storage_driver", string(cfg.StorageDriver),
			"registration_mode", string(cfg.RegistrationMode),
		)
		if serveErr := httpSrv.ListenAndServe(); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- serveErr
			return
		}
		errCh <- nil
	}()

	select {
	case serveErr := <-errCh:
		return serveErr
	case <-ctx.Done():
		logger.Info("shutting down clipgear-server")
		wsHub.Close()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutdownCtx)
		_ = apiSrv.Close()
		return <-errCh
	}
}

func runAdminCLI(ctx context.Context, svc *admin.Service, args []string, out io.Writer) error {
	if len(args) < 2 {
		return errors.New("usage: clipgear-server admin {invite create | user list | user create | user set-quota | user disable}")
	}

	group := args[0]
	action := args[1]
	flagArgs := args[2:]

	switch group {
	case "invite":
		switch action {
		case "create":
			fs := flag.NewFlagSet("admin invite create", flag.ContinueOnError)
			fs.SetOutput(io.Discard)
			code := fs.String("code", "", "custom invite code (auto-generated if empty)")
			maxUses := fs.Int("max-uses", 1, "maximum uses allowed")
			expiresHours := fs.Int("expires-hours", 0, "optional expiration in hours (0 = never)")
			ttl := fs.Duration("ttl", 0, "optional expiration duration (e.g. 168h)")
			if err := fs.Parse(flagArgs); err != nil {
				return err
			}
			if *maxUses <= 0 {
				return errors.New("--max-uses must be positive")
			}
			expiresIn := *ttl
			if expiresIn <= 0 && *expiresHours > 0 {
				expiresIn = time.Duration(*expiresHours) * time.Hour
			}
			inv, err := svc.CreateInviteCode(ctx, admin.CreateInviteParams{
				Code:      *code,
				MaxUses:   *maxUses,
				ExpiresIn: expiresIn,
			})
			if err != nil {
				return err
			}
			expText := "never"
			if inv.ExpiresAt != nil {
				expText = time.UnixMilli(*inv.ExpiresAt).UTC().Format(time.RFC3339)
			}
			fmt.Fprintf(out, "Invite code created: %s (max_uses=%d, expires_at=%s)\n", inv.Code, inv.MaxUses, expText)
			return nil

		case "list":
			invites, err := svc.ListInviteCodes(ctx)
			if err != nil {
				return err
			}
			tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "CODE\tUSED/MAX\tEXPIRES_AT")
			for _, inv := range invites {
				expText := "never"
				if inv.ExpiresAt != nil {
					expText = time.UnixMilli(*inv.ExpiresAt).UTC().Format(time.RFC3339)
				}
				fmt.Fprintf(tw, "%s\t%d/%d\t%s\n", inv.Code, inv.UsedCount, inv.MaxUses, expText)
			}
			return tw.Flush()

		default:
			return fmt.Errorf("unknown admin invite action %q", action)
		}

	case "user":
		switch action {
		case "list":
			users, err := svc.ListUsers(ctx)
			if err != nil {
				return err
			}
			tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "ID\tUSERNAME\tUSED_MB\tQUOTA_MB\tSTATUS")
			for _, u := range users {
				status := "active"
				if u.IsDisabled {
					status = "disabled"
				}
				usedMB := float64(u.UsedBytes) / (1024 * 1024)
				quotaMB := u.QuotaBytes / (1024 * 1024)
				fmt.Fprintf(tw, "%s\t%s\t%.2f\t%d\t%s\n", u.ID, u.Username, usedMB, quotaMB, status)
			}
			return tw.Flush()

		case "create":
			fs := flag.NewFlagSet("admin user create", flag.ContinueOnError)
			fs.SetOutput(io.Discard)
			username := fs.String("username", "", "username")
			password := fs.String("password", "", "login password")
			quotaMB := fs.Int64("quota-mb", 0, "storage quota in MB (0 = server default)")
			if err := fs.Parse(flagArgs); err != nil {
				return err
			}
			u, err := svc.CreateUser(ctx, *username, *password, *quotaMB)
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "User created: id=%s username=%s quota_mb=%d\n", u.ID, u.Username, u.QuotaBytes/(1024*1024))
			return nil

		case "set-quota":
			fs := flag.NewFlagSet("admin user set-quota", flag.ContinueOnError)
			fs.SetOutput(io.Discard)
			var target string
			fs.StringVar(&target, "username", "", "username or user UUID")
			fs.StringVar(&target, "user", "", "username or user UUID")
			quotaMB := fs.Int64("quota-mb", 0, "new storage quota in MB")
			if err := fs.Parse(flagArgs); err != nil {
				return err
			}
			if strings.TrimSpace(target) == "" && fs.NArg() > 0 {
				target = fs.Arg(0)
			}
			u, err := svc.SetUserQuotaMB(ctx, target, *quotaMB)
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "Updated quota: username=%s quota_mb=%d\n", u.Username, u.QuotaBytes/(1024*1024))
			return nil

		case "disable", "enable":
			fs := flag.NewFlagSet("admin user "+action, flag.ContinueOnError)
			fs.SetOutput(io.Discard)
			var target string
			fs.StringVar(&target, "username", "", "username or user UUID")
			fs.StringVar(&target, "user", "", "username or user UUID")
			enableFlag := fs.Bool("enable", action == "enable", "re-enable user instead of disabling")
			if err := fs.Parse(flagArgs); err != nil {
				return err
			}
			if strings.TrimSpace(target) == "" && fs.NArg() > 0 {
				target = fs.Arg(0)
			}
			disabled := !*enableFlag
			u, err := svc.SetUserDisabled(ctx, target, disabled)
			if err != nil {
				return err
			}
			state := "enabled"
			if u.IsDisabled {
				state = "disabled"
			}
			fmt.Fprintf(out, "User %s is now %s\n", u.Username, state)
			return nil

		default:
			return fmt.Errorf("unknown admin user action %q", action)
		}

	default:
		return fmt.Errorf("unknown admin command group %q", group)
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, `Usage:
  clipgear-server serve
  clipgear-server admin invite create [--code CODE] [--max-uses N] [--expires-hours H]
  clipgear-server admin user list
  clipgear-server admin user create --username NAME --password PASS [--quota-mb MB]
  clipgear-server admin user set-quota --username NAME --quota-mb MB
  clipgear-server admin user disable --username NAME [--enable]`)
}
