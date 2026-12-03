package hypervisor

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"html"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/masterzen/winrm"
)

// File upload over WinRM (Hyper-V and VMware Workstation backends).
//
// The data travels on the remote command's stdin as base64 lines, never on its
// command line: Windows caps a command line at 32,767 characters, so a chunk
// embedded in `powershell.exe -EncodedCommand <script>` made the host answer
// with a WS-Management fault ("received error response"). The winrm library
// sends stdin in separate Send requests, each kept under the host's
// MaxEnvelopeSizekb (500 KB by default).

const (
	// uploadLineRaw is the raw size of one base64 line (64 KiB once encoded).
	uploadLineRaw = 48 * 1024
	// uploadLinesPerSend lines go in one WinRM Send request: ~192 KiB of
	// base64, ~256 KiB once the library base64-encodes it again in the SOAP
	// body, well under the 500 KB default envelope limit.
	uploadLinesPerSend = 3
	// uploadBatchBytes is the raw size sent per remote command. Each command
	// reports the file length, so a lost stream is caught early.
	uploadBatchBytes = 32 << 20
)

// psInputRunner runs a PowerShell script on the Windows host with stdin fed
// from the given reader (nil for no input) and returns its trimmed stdout.
type psInputRunner func(ctx context.Context, script string, stdin io.Reader) (string, error)

// runWinRMPS runs script through powershell.exe -EncodedCommand on c, feeding
// stdin when it is not nil. It returns stdout, stderr and the exit code; a
// transport error carries the WS-Management fault text when there is one.
func runWinRMPS(ctx context.Context, c *winrm.Client, script string, stdin io.Reader) (string, string, int, error) {
	cmd := winrm.Powershell(script)
	if cmd == "" {
		return "", "", 1, errors.New("cannot encode the PowerShell script")
	}
	var stdout, stderr strings.Builder
	code, err := c.RunWithContextWithInput(ctx, cmd, &stdout, &stderr, stdin)
	if err != nil {
		return "", "", code, describeWinRMErr(err)
	}
	return stdout.String(), stderr.String(), code, nil
}

var (
	wsmanFaultText    = regexp.MustCompile(`<(?:\w+:)?Message>\s*([^<]+?)\s*</`)
	wsmanFaultReason  = regexp.MustCompile(`<(?:\w+:)?Text[^>]*>\s*([^<]+?)\s*</`)
	wsmanFaultMaxText = 300
)

// describeWinRMErr appends the host's fault message to a winrm library error
// (the library only says "received error response" and keeps the SOAP body).
func describeWinRMErr(err error) error {
	var ce *winrm.ExecuteCommandError
	if !errors.As(err, &ce) || ce.Body == "" {
		return err
	}
	var msg string
	for _, re := range []*regexp.Regexp{wsmanFaultText, wsmanFaultReason} {
		if m := re.FindStringSubmatch(ce.Body); m != nil {
			msg = strings.Join(strings.Fields(html.UnescapeString(m[1])), " ")
			break
		}
	}
	if msg == "" {
		return err
	}
	if len(msg) > wsmanFaultMaxText {
		msg = msg[:wsmanFaultMaxText] + "…"
	}
	return fmt.Errorf("%w: %s", err, msg)
}

// winrmUpload copies localPath to partialPath on the host, then moves it to
// destPath. Each batch is one remote command that writes its stdin lines to
// the partial file and prints the file length, which must match the bytes
// sent so far.
func winrmUpload(ctx context.Context, run psInputRunner, localPath, partialPath, destPath string, progress ProgressFunc) error {
	f, err := os.Open(localPath)
	if err != nil {
		return fmt.Errorf("open %q: %w", localPath, err)
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return fmt.Errorf("stat %q: %w", localPath, err)
	}
	total := st.Size()

	var done int64
	for first := true; first || done < total; first = false {
		if err := ctx.Err(); err != nil {
			return err
		}
		n := min(total-done, uploadBatchBytes)
		base := done
		src := &b64Lines{r: io.LimitReader(f, n)}
		if progress != nil {
			src.onSent = func(sent int64) { progress(base+sent, total) }
		}
		out, err := run(ctx, uploadStdinScript(partialPath, first), src)
		if err != nil {
			return fmt.Errorf("write at offset %d: %w", done, err)
		}
		if src.err != nil {
			return fmt.Errorf("read %q: %w", localPath, src.err)
		}
		if src.sent != n {
			return fmt.Errorf("read %q: got %d bytes at offset %d, want %d (file changed?)", localPath, src.sent, done, n)
		}
		done += n
		got, perr := strconv.ParseInt(lastLine(out), 10, 64)
		if perr != nil || got != done {
			return fmt.Errorf("host file %q holds %q bytes after offset %d, want %d", partialPath, lastLine(out), base, done)
		}
	}
	if _, err := run(ctx, finalizeUploadScript(partialPath, destPath), nil); err != nil {
		return fmt.Errorf("finalize %q: %w", destPath, err)
	}
	if progress != nil {
		progress(total, total)
	}
	return nil
}

// lastLine returns the last non-empty line of s, trimmed.
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// b64Lines turns raw bytes into base64 lines of uploadLineRaw bytes each. Its
// WriteTo hands io.Copy uploadLinesPerSend lines per Write, so the winrm
// library sends them in one request.
type b64Lines struct {
	r       io.Reader
	raw     []byte
	buf     []byte
	pending []byte
	eof     bool
	sent    int64 // raw bytes encoded so far
	err     error // read error other than EOF
	onSent  func(sent int64)
}

func (s *b64Lines) fill() {
	if s.raw == nil {
		s.raw = make([]byte, uploadLineRaw)
	}
	s.buf = s.buf[:0]
	for range uploadLinesPerSend {
		n, err := io.ReadFull(s.r, s.raw)
		if n > 0 {
			s.buf = base64.StdEncoding.AppendEncode(s.buf, s.raw[:n])
			s.buf = append(s.buf, '\n')
			s.sent += int64(n)
		}
		if err != nil {
			if err != io.EOF && err != io.ErrUnexpectedEOF {
				s.err = err
			}
			s.eof = true
			break
		}
	}
	s.pending = s.buf
	if len(s.pending) > 0 && s.onSent != nil {
		s.onSent(s.sent)
	}
}

// Read implements io.Reader.
func (s *b64Lines) Read(p []byte) (int, error) {
	for len(s.pending) == 0 {
		if s.eof {
			return 0, io.EOF
		}
		s.fill()
	}
	n := copy(p, s.pending)
	s.pending = s.pending[n:]
	return n, nil
}

// WriteTo implements io.WriterTo.
func (s *b64Lines) WriteTo(w io.Writer) (int64, error) {
	var written int64
	for {
		if len(s.pending) == 0 {
			if s.eof {
				return written, nil
			}
			s.fill()
			continue
		}
		n, err := w.Write(s.pending)
		written += int64(n)
		s.pending = s.pending[n:]
		if err != nil {
			return written, err
		}
	}
}
