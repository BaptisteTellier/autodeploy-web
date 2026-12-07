// Package hostsetup is the deployment's Finish step: after seed readiness it
// applies host settings that the seed cannot carry (timezone, password
// maximum age) over each appliance's Host Management API. It implements
// deploy.HostSetup and never fails a deployment: each node gets one result
// per setting.
package hostsetup

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/deploy"
	"github.com/BaptisteTellier/autodeploy-web/internal/hmc"
)

// FinishSettings names the settings this step owns.
var FinishSettings = []string{"Timezone", "PasswordMaxAge"}

// SeededFinishSettings maps each Finish setting that is also a seed or shared
// config key to that config field (rule G1: one value, two appliers). The
// seed applies the build's value at first boot; this step defaults to the
// same field, then checks it and corrects it. See the G1 test.
var SeededFinishSettings = map[string]string{"Timezone": "Timezone"}

// Action names stored in deploy.HostResult.Action.
const (
	ActionKey            = "Key"
	ActionTimezone       = "Timezone"
	ActionPasswordMaxAge = "PasswordMaxAge"
)

// Settings are the deploy-time host settings. Zero values mean "keep".
type Settings struct {
	// Timezone, when set, applies to every node (the deploy form override).
	Timezone string
	// NodeTimezones are the build Timezone values by node index, used for a
	// node when Timezone is empty.
	NodeTimezones map[int]string
	MaxAgeDays    *int
}

// Empty reports whether nothing is to be applied.
func (s Settings) Empty() bool {
	if s.Timezone != "" || s.MaxAgeDays != nil {
		return false
	}
	for _, tz := range s.NodeTimezones {
		if tz != "" {
			return false
		}
	}
	return true
}

// TimezoneFor returns the timezone to apply to node i ("" = keep).
func (s Settings) TimezoneFor(i int) string {
	if s.Timezone != "" {
		return s.Timezone
	}
	return s.NodeTimezones[i]
}

// ValidMaxAge accepts -1 (never expires) or 1 to 365 days.
func ValidMaxAge(n int) bool { return n == -1 || (n >= 1 && n <= 365) }

// KeyFunc returns the HMC key of node n of a deployment.
type KeyFunc func(deployID string, n int) (key string, ok bool)

// ClientFunc builds an HMC client (tests inject a fake base URL).
type ClientFunc func(host, key string) *hmc.Client

// Probe limits: one keys/self call, retried while the appliance does not
// answer or its Host Management service is not up yet (HTTP 502/503/504: on
// first boot it starts after the Veeam REST API).
const (
	ProbeInterval = 15 * time.Second
	ProbeLimit    = 10 * time.Minute
)

// Setup implements deploy.HostSetup.
type Setup struct {
	settings Settings
	keys     KeyFunc
	// Client, Now and Sleep are replaceable in tests.
	Client ClientFunc
	Now    func() time.Time
	Sleep  func(context.Context, time.Duration) error
}

// New returns the step for settings, finding keys with keys.
func New(s Settings, keys KeyFunc) *Setup {
	return &Setup{
		settings: s,
		keys:     keys,
		Client:   func(host, key string) *hmc.Client { return hmc.New(hmc.Config{Host: host, Key: key}) },
		Now:      time.Now,
		Sleep: func(ctx context.Context, d time.Duration) error {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-t.C:
				return nil
			}
		},
	}
}

var _ deploy.HostSetup = (*Setup)(nil)

// Run applies the settings to every seed node in parallel.
func (s *Setup) Run(ctx context.Context, deployID string, nodes []deploy.NodeDeploy, log func(string)) map[int][]deploy.HostResult {
	out := map[int][]deploy.HostResult{}
	if s.settings.Empty() {
		return out
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i, n := range nodes {
		if !n.Seed {
			continue
		}
		wg.Add(1)
		go func(i int, n deploy.NodeDeploy) {
			defer wg.Done()
			rs := s.node(ctx, deployID, i, n, log)
			mu.Lock()
			out[i] = rs
			mu.Unlock()
		}(i, n)
	}
	wg.Wait()
	return out
}

func (s *Setup) node(ctx context.Context, deployID string, i int, n deploy.NodeDeploy, log func(string)) []deploy.HostResult {
	tag := "[" + n.Name + "] "
	fail := func(action, msg string) []deploy.HostResult {
		log(tag + "host settings: " + msg)
		return []deploy.HostResult{{Action: action, OK: false, Message: msg}}
	}
	key, ok := s.keys(deployID, i)
	if !ok {
		return fail(ActionKey, "no HMC key for this node")
	}
	if n.IP == "" {
		return fail(ActionKey, "the node's IP address is not known")
	}
	c := s.Client(n.IP, key)
	if err := s.probe(ctx, c); err != nil {
		return fail(ActionKey, Describe(err))
	}
	var rs []deploy.HostResult
	if tz := s.settings.TimezoneFor(i); tz != "" {
		r := s.timezone(ctx, c, tz)
		log(tag + resultLine(r))
		rs = append(rs, r)
	}
	if p := s.settings.MaxAgeDays; p != nil {
		r := s.maxAge(ctx, c, *p)
		log(tag + resultLine(r))
		rs = append(rs, r)
	}
	return rs
}

func resultLine(r deploy.HostResult) string {
	status := "OK"
	if !r.OK {
		status = "FAILED"
	}
	return fmt.Sprintf("%s %s: %s", r.Action, status, r.Message)
}

// probe calls keys/self until it answers, retrying connection errors and
// "not ready" answers every ProbeInterval for up to ProbeLimit. Any other
// HTTP answer is final.
func (s *Setup) probe(ctx context.Context, c *hmc.Client) error {
	deadline := s.Now().Add(ProbeLimit)
	for {
		_, err := c.KeySelf(ctx)
		if err == nil || !(errors.Is(err, hmc.ErrUnreachable) || errors.Is(err, hmc.ErrNotReady)) {
			return err
		}
		if !s.Now().Add(ProbeInterval).Before(deadline) {
			return err
		}
		if serr := s.Sleep(ctx, ProbeInterval); serr != nil {
			return serr
		}
	}
}

func (s *Setup) timezone(ctx context.Context, c *hmc.Client, tz string) deploy.HostResult {
	r := deploy.HostResult{Action: ActionTimezone}
	cur, err := c.Time(ctx)
	if err != nil {
		r.Message = Describe(err)
		return r
	}
	if cur.Timezone == tz {
		r.OK, r.Message = true, "already "+tz
		return r
	}
	list, err := c.Timezones(ctx)
	if err != nil {
		r.Message = Describe(err)
		return r
	}
	found := false
	for _, v := range list {
		if v == tz {
			found = true
			break
		}
	}
	if !found {
		r.Message = "the appliance does not know timezone " + tz
		return r
	}
	if err := c.SetTimezone(ctx, tz); err != nil {
		r.Message = Describe(err)
		return r
	}
	back, err := c.Time(ctx)
	if err != nil || back.Timezone != tz {
		r.Message = "set, but the appliance reports " + back.Timezone
		if err != nil {
			r.Message = "set, but the read-back failed: " + Describe(err)
		}
		return r
	}
	r.OK, r.Message = true, "set to "+tz
	return r
}

func (s *Setup) maxAge(ctx context.Context, c *hmc.Client, days int) deploy.HostResult {
	r := deploy.HostResult{Action: ActionPasswordMaxAge}
	if !ValidMaxAge(days) {
		r.Message = fmt.Sprintf("invalid value %d (use -1 or 1 to 365)", days)
		return r
	}
	cur, err := c.PasswordMaxAge(ctx)
	if err != nil {
		r.Message = Describe(err)
		return r
	}
	if cur == days {
		r.OK, r.Message = true, "already "+maxAgeText(days)
		return r
	}
	if err := c.SetPasswordMaxAge(ctx, days); err != nil {
		r.Message = Describe(err)
		return r
	}
	back, err := c.PasswordMaxAge(ctx)
	if err != nil || back != days {
		r.Message = fmt.Sprintf("set, but the appliance reports %d", back)
		if err != nil {
			r.Message = "set, but the read-back failed: " + Describe(err)
		}
		return r
	}
	r.OK, r.Message = true, "set to "+maxAgeText(days)
	return r
}

func maxAgeText(days int) string {
	if days == -1 {
		return "never expires"
	}
	return fmt.Sprintf("%d days", days)
}

// Describe turns an HMC error into a plain sentence (English; the UI maps
// the leading condition to its own strings).
func Describe(err error) string {
	var he *hmc.Error
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.Canceled):
		return "stopped"
	case errors.Is(err, hmc.ErrUnauthorized):
		msg := "the appliance refused the key (401)"
		if errors.As(err, &he) && he.Type != "" && he.Type != "GenericError" {
			msg += ": " + he.Type
		}
		return msg + ". The autodeploy-api account may need a first login, a password change or MFA setup; or the key expired or was revoked"
	case errors.Is(err, hmc.ErrForbidden):
		if errors.As(err, &he) && len(he.RequiredScopes) > 0 {
			return "the key lacks the scope " + strings.Join(he.RequiredScopes, ", ")
		}
		if errors.As(err, &he) && he.Type == "SecofApprovalRequired" {
			return "the change waits for Security Officer approval"
		}
		return "the key is not allowed to do this (403)"
	case errors.Is(err, hmc.ErrNotFound):
		return "the Host Management API is not available on this appliance (Veeam 13.2 or later is required)"
	case errors.Is(err, hmc.ErrNotReady):
		return fmt.Sprintf("the Host Management service of the appliance is not ready (%s)", httpStatus(err))
	case errors.Is(err, hmc.ErrUnreachable), errors.Is(err, context.DeadlineExceeded):
		return "the appliance did not answer on port " + hmc.Port
	}
	return err.Error()
}

// httpStatus is "HTTP <code>" of an HMC error.
func httpStatus(err error) string {
	var he *hmc.Error
	if errors.As(err, &he) {
		return fmt.Sprintf("HTTP %d", he.Status)
	}
	return "no HTTP status"
}
