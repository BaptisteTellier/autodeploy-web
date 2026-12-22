package wiring

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/veeam"
)

// relay is a backup server that reaches the node only from the third question on.
func relay(t *testing.T) (TargetVBR, *int) {
	t.Helper()
	asked := 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/oauth2/token"):
			_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "t"})
		case strings.HasSuffix(r.URL.Path, "/connectionCertificate"):
			asked++
			if asked < 3 {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"message":"host is not available"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"fingerprint": "AB"})
		default:
			t.Errorf("unexpected call %s", r.URL.Path)
		}
	}))
	t.Cleanup(srv.Close)
	host, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	n, _ := strconv.Atoi(port)
	return TargetVBR{Address: host, Port: n, Username: "u", Password: "p", Insecure: true, Indirect: true}, &asked
}

func TestInstalledThroughAsksTheBackupServer(t *testing.T) {
	target, _ := relay(t)
	installed := InstalledThrough(target)
	got := []bool{installed(context.Background(), "10.9.9.9"), installed(context.Background(), "10.9.9.9"), installed(context.Background(), "10.9.9.9")}
	if got[0] || got[1] || !got[2] {
		t.Errorf("got %v, want false false true", got)
	}
}

func TestWaitNodeUpThrough(t *testing.T) {
	defer func(d time.Duration) { throughPoll = d }(throughPoll)
	throughPoll = time.Millisecond
	target, asked := relay(t)
	client := veeam.New(veeam.Config{BaseURL: "https://" + net.JoinHostPort(target.Address, strconv.Itoa(target.Port)), Username: "u", Password: "p", Insecure: true})
	if err := client.Authenticate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := waitNodeUpThrough(context.Background(), client, "10.9.9.9", func(string) {}); err != nil {
		t.Fatal(err)
	}
	if *asked != 3 {
		t.Errorf("asked %d times, want 3", *asked)
	}
}
