package server

import (
	"context"
	"errors"
	"net"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/config"
	"github.com/BaptisteTellier/autodeploy-web/internal/deploy"
	"github.com/BaptisteTellier/autodeploy-web/internal/veeam"
	"github.com/BaptisteTellier/autodeploy-web/internal/wiring"
)

// seedReadyOpts are the knobs of the seed readiness check. The defaults are the
// production values; tests replace them.
type seedReadyOpts struct {
	// baseURL returns the REST base URL of the appliance at ip.
	baseURL func(ip string) string
	// tempSettle bounds the wait of a VSA whose admin password is temporary: it
	// ends early when the login succeeds or says "password change required",
	// and otherwise after tempSettle (the 5-minute settle of design D5).
	tempSettle time.Duration
	// tempPoll is the login retry cadence for that wait.
	tempPoll time.Duration
}

var defaultSeedReadyOpts = seedReadyOpts{
	baseURL:    func(ip string) string { return "https://" + net.JoinHostPort(ip, "9419") },
	tempSettle: deploy.DefaultSeedSettle,
	tempPoll:   20 * time.Second,
}

// seedReadyHook builds deploy.Spec.Ready: the "configured" probe of seed nodes
// (design D5). cfgs holds the config of every seed output of the deployment by
// job id; the hook finds the node's by n.OutputID. Nil when there is none.
//
//   - VSA, admin password not temporary: a REST login succeeds with the seeded
//     password (wiring's WaitReady). LAB-DEPENDENT (open question 1): it is
//     assumed to prove that Host Management applied the user-data.
//   - VSA, temporary admin password: the login cannot succeed as such, so a
//     "password change required" answer (veeam.ErrPasswordChangeRequired) counts
//     as configured, bounded by the 5-minute settle (S3.10).
//   - VIA, VIAiscsi, VIAHR (no REST API): deploy.ErrSettle, i.e. the fixed settle.
func seedReadyHook(cfgs map[string]config.Config) deploy.ReadyFunc {
	return seedReadyHookWith(cfgs, defaultSeedReadyOpts)
}

func seedReadyHookWith(cfgs map[string]config.Config, opts seedReadyOpts) deploy.ReadyFunc {
	if len(cfgs) == 0 {
		return nil
	}
	return func(ctx context.Context, n deploy.NodeDeploy, ip string, log func(string)) error {
		cfg, ok := cfgs[n.OutputID]
		if !ok || cfg.ApplianceType != "VSA" || cfg.VeeamAdminPassword == "" {
			return deploy.ErrSettle
		}
		client := veeam.New(veeam.Config{
			BaseURL:  opts.baseURL(ip),
			Username: "veeamadmin",
			Password: cfg.VeeamAdminPassword,
			Insecure: true, // self-signed appliance certificate
		})
		defer func() {
			lctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			client.Logout(lctx) // best effort
		}()
		if !bool(cfg.VeeamAdminIsTempPassword) {
			return wiring.WaitReady(ctx, client, log)
		}
		return waitTempPasswordConfigured(ctx, client, log, opts)
	}
}

// waitTempPasswordConfigured waits for a VSA whose admin password is temporary:
// configured once the login works or the appliance asks for a password change,
// or once tempSettle has passed.
func waitTempPasswordConfigured(ctx context.Context, client *veeam.Client, log func(string), opts seedReadyOpts) error {
	settle := time.NewTimer(opts.tempSettle)
	defer settle.Stop()
	for {
		err := client.Authenticate(ctx)
		if err == nil || errors.Is(err, veeam.ErrPasswordChangeRequired) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-settle.C:
			log("temporary admin password: no password-change answer, assuming the configuration was applied after the settle delay")
			return nil
		case <-time.After(opts.tempPoll):
			log("…waiting for the VSA to apply its configuration (temporary admin password)")
		}
	}
}
