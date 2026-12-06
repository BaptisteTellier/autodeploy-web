package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/config"
	"github.com/BaptisteTellier/autodeploy-web/internal/craftapi"
	"github.com/BaptisteTellier/autodeploy-web/internal/deploy"
	"github.com/BaptisteTellier/autodeploy-web/internal/hmc"
	"github.com/BaptisteTellier/autodeploy-web/internal/job"
	"github.com/BaptisteTellier/autodeploy-web/internal/secretbox"
	"github.com/BaptisteTellier/autodeploy-web/internal/server"
)

// Injected at build time via -ldflags "-X main.version=... -X main.commit=... -X main.date=...".
var (
	version = "dev"
	commit  = ""
	date    = ""
)

// shortCommit returns the first 7 chars of the build commit SHA (or "").
func shortCommit() string {
	if len(commit) >= 7 {
		return commit[:7]
	}
	return commit
}

func main() {
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	log.Printf("autodeploy-web %s (commit %s, built %s) starting", version, shortCommit(), date)

	addr := envDefault("LISTEN_ADDR", ":8080")
	dataDir := envDefault("DATA_DIR", "/data")
	autodeployDir := envDefault("AUTODEPLOY_DIR", "/opt/autodeploy")
	psScript := envDefault("PS_SCRIPT", "autodeploy.ps1")
	concurrency := envInt("WORKER_CONCURRENCY", 1)

	if err := config.EnsureDataLayout(dataDir); err != nil {
		log.Fatalf("data layout: %v", err)
	}
	// Tighten modes of files written before 0600/0700 became the default.
	if changed, failed := config.TightenModes(dataDir); changed > 0 || failed > 0 {
		log.Printf("data dir permissions: %d tightened, %d could not be changed", changed, failed)
	}

	settingsPath := filepath.Join(dataDir, "settings.json")
	settings := config.LoadSettings(settingsPath)

	// Clear any stale per-job staging dirs left over from a crash, then
	// recreate the empty work directory so it's ready for new jobs.
	workDir := filepath.Join(dataDir, "work")
	_ = os.RemoveAll(workDir)
	_ = os.MkdirAll(workDir, 0o700)

	store := config.NewStore(dataDir + "/configs")

	jobStore, err := job.OpenStore(filepath.Join(dataDir, "jobs.db"))
	if err != nil {
		log.Fatalf("job store: %v", err)
	}
	defer jobStore.Close()

	mgr := job.NewManager(job.Options{
		DataDir:       dataDir,
		AutodeployDir: autodeployDir,
		PSScript:      psScript,
		MaxConcurrent: concurrency,
		KeepCompleted: settings.MaxHistory,
		Store:         jobStore,
	})

	deployStore, err := deploy.OpenStore(filepath.Join(dataDir, "deployments.db"))
	if err != nil {
		log.Fatalf("deploy store: %v", err)
	}
	defer deployStore.Close()

	deployMgr := deploy.NewManager(deployStore)
	deployMgr.SetKeepCompleted(settings.MaxHistory)
	deployMgr.SetWorkDir(workDir) // seed deployments keep their temporary seed copy here
	deployPresets := deploy.NewPresetStore(filepath.Join(dataDir, "deploy-presets"))
	craftPresets := craftapi.NewPresetStore(filepath.Join(dataDir, "craft-presets"))
	// Saved connections. Their passwords are sealed with data/secrets.key; when
	// that key cannot be opened, connections still save, without passwords.
	secretBox, err := secretbox.Open(dataDir)
	if err != nil {
		log.Printf("saved passwords disabled: %v", err)
		secretBox = nil
	}
	connections := deploy.NewConnectionStore(filepath.Join(dataDir, "connections"), secretBox)
	// Host Management API keys, sealed with the same box. Without the box the
	// store is nil: generated keys still work from the build output, pasting is
	// refused.
	var hmcKeys *hmc.KeyStore
	if secretBox != nil {
		if hmcKeys, err = hmc.NewKeyStore(filepath.Join(dataDir, "hmc-keys"), secretBox); err != nil {
			log.Printf("hmc key store disabled: %v", err)
			hmcKeys = nil
		}
	}
	server.SweepHMCKeys(hmcKeys, deployMgr)

	// ADMIN_PASSWORD longer than bcrypt's 72-byte limit would be dropped and leave
	// /setup open: refuse to start instead.
	if err := server.ValidateEnvPassword(os.Getenv("ADMIN_PASSWORD")); err != nil {
		log.Fatalf("auth: %v", err)
	}

	srv, err := server.New(server.Deps{
		Version:       version,
		Commit:        shortCommit(),
		BuildDate:     date,
		DataDir:       dataDir,
		AutodeployDir: autodeployDir,
		SettingsPath:  settingsPath,
		Store:         store,
		JobManager:    mgr,
		DeployManager: deployMgr,
		DeployPresets: deployPresets,
		CraftPresets:  craftPresets,
		Connections:   connections,
		HMCKeys:       hmcKeys,

		AdminPasswordHash: os.Getenv("ADMIN_PASSWORD_HASH"),
		AdminPassword:     os.Getenv("ADMIN_PASSWORD"),
	})
	if err != nil {
		log.Fatalf("auth: %v", err)
	}

	// AUTH_DISABLED was removed: the login is always on. Refuse to start when it
	// is still set and no password exists, because /setup would then be open to
	// the first LAN visitor.
	if envBool("AUTH_DISABLED", false) {
		log.Printf("WARNING: AUTH_DISABLED is no longer supported and is ignored; the admin login is always required")
		if !srv.PasswordConfigured() {
			log.Fatalf("auth: AUTH_DISABLED is set but no admin password is configured; set ADMIN_PASSWORD (or ADMIN_PASSWORD_HASH) or run /setup on a firewalled port first")
		}
	}

	httpSrv := &http.Server{
		Addr:              addr,
		Handler:           srv.Routes(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		log.Printf("listening on %s", addr)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("http: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	log.Println("shutting down")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(ctx)
	// A seed deployment's run-end clean-up (detach the CDs, delete the seed from
	// the hypervisor) can take up to 2 minutes, so the deploy manager gets its own
	// 2.5-minute deadline instead of sharing the 10-second one. The container
	// needs stop_grace_period: 3m for this to finish. A clean-up cut short leaves
	// the seed "pending" and the deployment page shows the banner.
	deployCtx, deployCancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer deployCancel()
	deployMgr.Shutdown(deployCtx)
	mgr.Shutdown(ctx)
	log.Println("bye")
}

func envDefault(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// envBool parses a boolean env var (1/t/true/0/f/false…) with a default.
func envBool(k string, def bool) bool {
	if v := os.Getenv(k); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return def
}

func envInt(k string, def int) int {
	v := os.Getenv(k)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return def
	}
	return n
}
