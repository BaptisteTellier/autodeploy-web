package hypervisor

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/masterzen/winrm"
)

// fakeHost emulates the upload scripts on a Windows host: it decodes the
// base64 lines it gets on stdin into an in-memory file and prints its length.
type fakeHost struct {
	files     map[string][]byte
	scripts   []string
	maxScript int // longest script seen (the command line must stay short)
	maxWrite  int // largest single stdin Write
}

type writeSizer struct {
	h *fakeHost
	w io.Writer
}

func (ws writeSizer) Write(p []byte) (int, error) {
	ws.h.maxWrite = max(ws.h.maxWrite, len(p))
	return ws.w.Write(p)
}

func (h *fakeHost) run(_ context.Context, script string, stdin io.Reader) (string, error) {
	h.scripts = append(h.scripts, script)
	h.maxScript = max(h.maxScript, len(script))
	if strings.Contains(script, "Move-Item") {
		return "", nil
	}
	dest := between(script, "$dest = '", "'")
	var raw bytes.Buffer
	_, _ = io.Copy(writeSizer{h, &raw}, stdin)
	if strings.Contains(script, "FileMode]::Create") {
		h.files[dest] = nil
	}
	sc := bufio.NewScanner(&raw)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		b, err := base64.StdEncoding.DecodeString(sc.Text())
		if err != nil {
			return "", err
		}
		h.files[dest] = append(h.files[dest], b...)
	}
	return fmt.Sprintf("%d", len(h.files[dest])), nil
}

func between(s, start, end string) string {
	i := strings.Index(s, start)
	if i < 0 {
		return ""
	}
	s = s[i+len(start):]
	return s[:strings.Index(s, end)]
}

func TestWinRMUploadStreamsOnStdin(t *testing.T) {
	for _, size := range []int{0, 1, uploadLineRaw, uploadLineRaw*uploadLinesPerSend + 7, uploadBatchBytes + 12345} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			data := make([]byte, size)
			for i := range data {
				data[i] = byte(i*7 + i/251)
			}
			local := filepath.Join(t.TempDir(), "seed.iso")
			if err := os.WriteFile(local, data, 0o600); err != nil {
				t.Fatal(err)
			}
			h := &fakeHost{files: map[string][]byte{}}
			var last, calls int64
			prog := func(done, total int64) {
				if done < last || total != int64(size) {
					t.Errorf("progress went %d -> %d of %d", last, done, total)
				}
				last = done
				calls++
			}
			if err := winrmUpload(context.Background(), h.run, local, `C:\ISO\seed.iso.partial`, `C:\ISO\seed.iso`, prog); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(h.files[`C:\ISO\seed.iso.partial`], data) {
				t.Fatalf("host file differs from local file (got %d bytes, want %d)", len(h.files[`C:\ISO\seed.iso.partial`]), size)
			}
			if !strings.Contains(h.scripts[len(h.scripts)-1], "Move-Item") {
				t.Fatalf("last script is not the finalize step")
			}
			if last != int64(size) || calls == 0 {
				t.Fatalf("final progress = %d after %d calls, want %d", last, calls, size)
			}
			// The data must never ride on the command line (Windows caps it at
			// 32,767 characters, and the script is UTF-16 + base64 encoded).
			if h.maxScript > 2000 {
				t.Fatalf("script of %d chars: data is on the command line", h.maxScript)
			}
			// Each stdin Write becomes one WinRM Send request; keep it far below
			// the 500 KB default MaxEnvelopeSizekb once base64-encoded again.
			if enc := base64.StdEncoding.EncodedLen(h.maxWrite); enc > 400*1024 {
				t.Fatalf("stdin write of %d bytes (%d encoded) exceeds the envelope budget", h.maxWrite, enc)
			}
		})
	}
}

func TestWinRMUploadDetectsShortHostFile(t *testing.T) {
	local := filepath.Join(t.TempDir(), "seed.iso")
	if err := os.WriteFile(local, []byte("hello world"), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(_ context.Context, script string, stdin io.Reader) (string, error) {
		if stdin != nil {
			_, _ = io.Copy(io.Discard, stdin)
		}
		return "0", nil // host never saw the data
	}
	err := winrmUpload(context.Background(), run, local, `C:\ISO\a.partial`, `C:\ISO\a`, nil)
	if err == nil || !strings.Contains(err.Error(), "want 11") {
		t.Fatalf("err = %v, want a length mismatch", err)
	}
}

func TestDescribeWinRMErrAddsFaultMessage(t *testing.T) {
	body := `<s:Envelope><s:Body><s:Fault><s:Reason><s:Text xml:lang="en-US">The WS-Management service cannot process the request.</s:Text></s:Reason>` +
		`<s:Detail><f:WSManFault Code="2147942606"><f:Message>The command line is too long. </f:Message></f:WSManFault></s:Detail></s:Fault></s:Body></s:Envelope>`
	err := describeWinRMErr(&winrm.ExecuteCommandError{Inner: errors.New("received error response"), Body: body})
	if got := err.Error(); got != "received error response: The command line is too long." {
		t.Fatalf("got %q", got)
	}
	plain := errors.New("dial tcp: refused")
	if describeWinRMErr(plain) != plain {
		t.Fatal("non-WinRM errors must pass through unchanged")
	}
}
